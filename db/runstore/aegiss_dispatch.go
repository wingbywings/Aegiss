package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

const maxStepAttempts = 3

type StepAttempt struct {
	RestoredSkill bool      `json:"-"`
	Planner       AgentRole `json:"-"`
	Executor      AgentRole `json:"-"`
	Run           ProjectRun
	ID            int64
	Step          taskplan.Step
}

type RunArtifact struct {
	Name           string `json:"name"`
	AttemptID      int64  `json:"-"`
	StepKey        string `json:"step_key,omitempty"`
	SHA256         string `json:"sha256"`
	Size           int64  `json:"size_bytes"`
	StorageRun     int64  `json:"source_run_id,string,omitempty"`
	StorageAttempt int64  `json:"source_attempt_id,string,omitempty"`
}

type StepInput struct {
	Artifact RunArtifact
	Path     string
}

const readyStep = `
	NOT t.retired AND t.state = 'pending' AND NOT EXISTS (
		SELECT 1 FROM public.run_step_dependencies d
		JOIN public.run_steps p ON (p.project_id,p.run_id,p.step_key) = (d.project_id,d.run_id,d.prerequisite)
		WHERE (d.project_id,d.run_id,d.step_key) = (t.project_id,t.run_id,t.step_key) AND p.state <> 'succeeded'
	)
`

func (s *AegissStore) ClaimRunStep(ctx context.Context) (StepAttempt, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return StepAttempt{}, err
	}
	defer tx.Rollback()
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+`
		FROM public.runs r WHERE state = 'running' AND (
			EXISTS (SELECT 1 FROM public.run_steps t WHERE (t.project_id,t.run_id) = (r.project_id,r.id)
				AND `+readyStep+`)
			AND (SELECT count(*) FROM public.run_attempts active WHERE (active.project_id,active.run_id,active.generation)=(r.project_id,r.id,r.generation)
				AND active.state='running' AND active.lease_until>clock_timestamp()) < r.worker_limit
			OR EXISTS (SELECT 1 FROM public.run_attempts a WHERE (a.project_id,a.run_id) = (r.project_id,r.id)
				AND a.state = 'running' AND (a.generation <> r.generation OR a.lease_until <= clock_timestamp()))
		)
		ORDER BY (SELECT count(*) FROM public.run_attempts live WHERE live.run_id=r.id AND live.project_id=r.project_id AND live.state='running'),id FOR UPDATE SKIP LOCKED LIMIT 1`))
	if err != nil {
		return StepAttempt{}, err
	}

	var unknown string
	err = tx.QueryRowContext(ctx, `UPDATE public.run_attempts SET state = 'unknown',
		receipt = '{"reason":"external operation requires reconciliation"}'
		WHERE id = (
			SELECT id FROM public.run_attempts
			WHERE project_id = $1 AND run_id = $2 AND state = 'running' AND effect = 'external'
				AND (generation <> $3 OR lease_until <= clock_timestamp())
			ORDER BY id LIMIT 1
		) RETURNING step_key`, run.ProjectID, run.ID, run.Generation).Scan(&unknown)
	if err == nil {
		if _, err := transitionRun(ctx, tx, run, "blocked", "run.blocked", map[string]string{
			"state": "blocked", "step": unknown, "reason": "external receipt needs manual reconciliation",
		}); err != nil {
			return StepAttempt{}, err
		}
		if err := tx.Commit(); err != nil {
			return StepAttempt{}, err
		}
		return StepAttempt{}, sql.ErrNoRows
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return StepAttempt{}, err
	}
	if err := expireAttempts(ctx, tx, run); err != nil {
		return StepAttempt{}, err
	}
	var step string
	var raw []byte
	var attempts int
	err = tx.QueryRowContext(ctx, `SELECT t.step_key,t.spec,t.attempt_count FROM public.run_steps t
		WHERE t.project_id = $1 AND t.run_id = $2 AND `+readyStep+` ORDER BY position LIMIT 1`,
		run.ProjectID, run.ID).Scan(&step, &raw, &attempts)
	if err != nil {
		return StepAttempt{}, err
	}
	if attempts >= maxStepAttempts {
		if _, err := transitionRun(ctx, tx, run, "failed", "run.failed", map[string]string{"reason": "step recovery limit reached", "step": step}); err != nil {
			return StepAttempt{}, err
		}
		if err := tx.Commit(); err != nil {
			return StepAttempt{}, err
		}
		return StepAttempt{}, sql.ErrNoRows
	}
	claim := StepAttempt{Run: run}
	if err := json.Unmarshal(raw, &claim.Step); err != nil {
		return StepAttempt{}, err
	}
	if err := tx.QueryRowContext(ctx, `INSERT INTO public.run_attempts(project_id,run_id,step_key,generation,number,state,lease_until)
		SELECT $1,$2,$3,$4,COALESCE(max(number),0)+1,'running',clock_timestamp() + interval '45 seconds'
        FROM public.run_attempts WHERE project_id=$1 AND run_id=$2 AND step_key=$3 RETURNING id`,
		run.ProjectID, run.ID, step, run.Generation).Scan(&claim.ID); err != nil {
		return StepAttempt{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.run_steps SET state = 'running', attempt_count = attempt_count + 1
		WHERE project_id = $1 AND run_id = $2 AND step_key = $3`, run.ProjectID, run.ID, step); err != nil {
		return StepAttempt{}, err
	}
	updated, err := transitionRun(ctx, tx, run, "running", "step.claimed", map[string]string{"step": step})
	if err != nil {
		return StepAttempt{}, err
	}
	var parent int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM public.agent_sessions WHERE project_id=$1 AND run_id=$2 AND path='planner' AND state='completed' ORDER BY id DESC LIMIT 1`, run.ProjectID, run.ID).Scan(&parent)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return StepAttempt{}, err
	}
	if parent != 0 {
		root, err := scanAgentSession(tx.QueryRowContext(ctx, `SELECT `+sessionFields+sessionJoin+`WHERE s.project_id=$1 AND s.run_id=$2 AND s.id=$3`, run.ProjectID, run.ID, parent))
		if err != nil {
			return StepAttempt{}, err
		}
		claim.Planner = root.Role
	} else {
		// A replay has no planning session. Recover the approval role separately
		// from the worker that owns the restored operations.
		claim.RestoredSkill = claim.Step.Skill != nil
		var planner string
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(nullif(definition->>'planner_role',''),'planner')
 FROM public.task_revisions WHERE project_id=$1 AND task_id=$2 AND revision=$3`, run.ProjectID, run.TaskID, run.TaskRevision).Scan(&planner); err != nil {
			return StepAttempt{}, err
		}
		if err := bindRunRole(ctx, tx, run, planner); err != nil {
			return StepAttempt{}, err
		}
		claim.Planner, err = scanRole(tx.QueryRowContext(ctx, `SELECT `+roleFields+` FROM public.run_role_bindings b JOIN public.agent_versions v USING(project_id,role_key,version)`+roleModelJoin+`
 WHERE b.project_id=$1 AND b.run_id=$2 AND b.role_key=$3 AND v.kind='planner'`, run.ProjectID, run.ID, planner))
		if err != nil {
			return StepAttempt{}, err
		}
	}
	// Output ownership is unique in a validated plan. Match the committed
	// proposal in this planning claim, even if a later round renamed its keys.
	key, path, depth, slot := "", "planner/execute/"+step, 1, 1
	if parent != 0 {
		var owner int64
		var workerKey, workerPath string
		outputs, err := json.Marshal(claim.Step.Outputs)
		if err != nil {
			return StepAttempt{}, err
		}
		err = tx.QueryRowContext(ctx, `SELECT s.id,s.role_key,s.path,(s.snapshot->>'worker_slot')::int
 FROM public.agent_sessions s JOIN public.agent_proposals p ON (s.project_id,s.run_id,s.id)=(p.project_id,p.run_id,p.session_id)
 WHERE s.project_id=$1 AND s.run_id=$2 AND s.parent_id=$3 AND s.state='completed'
 AND s.snapshot ? 'worker_slot' AND p.state='committed'
 AND EXISTS(SELECT FROM jsonb_array_elements(p.steps) op WHERE op->'outputs'=$4::jsonb AND op->>'operation'=$5)`,
			run.ProjectID, run.ID, parent, outputs, claim.Step.Operation).Scan(&owner, &workerKey, &workerPath, &slot)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return StepAttempt{}, err
		}
		if err == nil {
			parent, key, path, depth = owner, workerKey, workerPath+"/execute/"+step, 2
		}
	}
	if key == "" {
		key, err = slotRole(ctx, tx, run.ProjectID, slot)
		if err != nil {
			return StepAttempt{}, err
		}
	}
	session, err := insertAgentSession(ctx, tx, updated, parent, claim.ID, key, "worker", path, depth,
		sessionScope{Step: step, Inputs: claim.Step.Inputs, Outputs: claim.Step.Outputs, WorkerSlot: slot})
	if err != nil {
		return StepAttempt{}, err
	}
	claim.Executor = session.Role
	if err = insertAgentTrace(ctx, tx, updated, session.ID, "tool.called", claim.Step.Operation); err != nil {
		return StepAttempt{}, err
	}
	return claim, tx.Commit()
}

func expireAttempts(ctx context.Context, tx *sql.Tx, run ProjectRun) error {
	_, err := tx.ExecContext(ctx, `WITH expired AS (
		UPDATE public.run_attempts SET state = 'expired', receipt = '{"reason":"lease expired"}'
		WHERE project_id = $1 AND run_id = $2 AND state = 'running' AND effect = 'file'
		AND (generation <> $3 OR lease_until <= clock_timestamp()) RETURNING step_key
	)
	UPDATE public.run_steps SET state = 'pending' WHERE project_id = $1 AND run_id = $2 AND step_key IN (SELECT step_key FROM expired)`,
		run.ProjectID, run.ID, run.Generation)
	return err
}

func (s *AegissStore) RunStepInputs(ctx context.Context, claim StepAttempt) ([]StepInput, error) {
	inputs := make([]StepInput, 0, len(claim.Step.Inputs))
	for _, ref := range claim.Step.Inputs {
		var input StepInput
		if strings.HasPrefix(ref, "input:") {
			id, err := strconv.ParseInt(strings.TrimPrefix(ref, "input:"), 10, 64)
			if err != nil {
				return nil, err
			}
			err = s.pool.QueryRowContext(ctx, `SELECT snapshot->>'path', snapshot->>'sha256', (snapshot->>'size_bytes')::bigint
				FROM public.run_inputs WHERE project_id = $1 AND run_id = $2 AND upload_id = $3`,
				claim.Run.ProjectID, claim.Run.ID, id).Scan(&input.Path, &input.Artifact.SHA256, &input.Artifact.Size)
			if err != nil {
				return nil, err
			}
		} else {
			name, found := strings.CutPrefix(ref, "artifact:")
			if !found {
				return nil, errors.New("invalid input reference")
			}
			artifact, err := s.GetRunArtifact(ctx, claim.Run.ProjectID, claim.Run.ID, name)
			if err != nil {
				return nil, err
			}
			input.Artifact = artifact
		}
		inputs = append(inputs, input)
	}
	return inputs, nil
}

func (s *AegissStore) VerifyRunAttempt(ctx context.Context, claim StepAttempt) (bool, error) {
	var active bool
	err := s.pool.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM public.run_attempts a JOIN public.runs r
		ON (r.project_id,r.id,r.generation) = (a.project_id,a.run_id,a.generation)
		WHERE a.project_id = $1 AND a.run_id = $2 AND a.id = $3 AND a.state = 'running'
		AND a.lease_until > clock_timestamp() AND r.state = 'running'
	)`, claim.Run.ProjectID, claim.Run.ID, claim.ID).Scan(&active)
	return active, err
}

func (s *AegissStore) FinishRunStep(ctx context.Context, claim StepAttempt, artifacts []RunArtifact, reason string) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+`
		FROM public.runs WHERE project_id = $1 AND id = $2 FOR UPDATE`, claim.Run.ProjectID, claim.Run.ID))
	if err != nil {
		return err
	}
	if run.State != "running" || run.Generation != claim.Run.Generation {
		return ErrAegissStale
	}
	stepState := "succeeded"
	if reason != "" {
		stepState = "failed"
	} else if len(artifacts) != len(claim.Step.Outputs) {
		return errors.New("verified receipt lacks required outputs")
	}
	receipt, err := json.Marshal(struct {
		Reason    string        `json:"reason"`
		Artifacts []RunArtifact `json:"artifacts"`
	}{reason, artifacts})
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE public.run_attempts SET state = $5, receipt = $6
		WHERE project_id = $1 AND run_id = $2 AND id = $3 AND generation = $4
			AND state = 'running' AND lease_until > clock_timestamp()`,
		run.ProjectID, run.ID, claim.ID, run.Generation, stepState, receipt)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows != 1 {
		return ErrAegissStale
	}

	if reason == "" {
		for i, artifact := range artifacts {
			if artifact.Name != claim.Step.Outputs[i] {
				return errors.New("unexpected output in verified receipt")
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO public.run_artifacts(project_id,run_id,name,attempt_id,sha256,size_bytes)
				VALUES ($1,$2,$3,$4,$5,$6)`, run.ProjectID, run.ID, artifact.Name, claim.ID, artifact.SHA256, artifact.Size); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.run_steps SET state = $4
		WHERE project_id = $1 AND run_id = $2 AND step_key = $3`, run.ProjectID, run.ID, claim.Step.Key, stepState); err != nil {
		return err
	}

	next, event := "running", "step.succeeded"
	if reason != "" {
		next, event = "failed", "run.failed"
	} else {
		var unfinished bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.run_steps
			WHERE project_id = $1 AND run_id = $2 AND NOT retired AND state <> 'succeeded')`, run.ProjectID, run.ID).Scan(&unfinished); err != nil {
			return err
		}
		if !unfinished {
			next, event = "evaluating", "run.evaluating"
		}
	}
	if reason == "file operation failed" || (next == "evaluating" && run.More) {
		feedback := "intermediate_results_ready"
		if reason != "" {
			feedback = fmt.Sprintf("%s: %s column=%q inputs=%v", reason, claim.Step.Operation, claim.Step.Column, claim.Step.Inputs)
		}
		queued, err := queueFeedback(ctx, tx, run, feedback, false)
		if err != nil {
			return err
		}
		if queued {
			return tx.Commit()
		}
		if run.More {
			next, event, reason = "blocked", "run.blocked", "automatic continuation unavailable"
		}
	}
	payload := map[string]any{
		"step": claim.Step.Key, "reason": reason, "state": next,
	}
	if _, err := transitionRun(ctx, tx, run, next, event, payload); err != nil {
		return err
	}
	return tx.Commit()
}

func transitionRun(ctx context.Context, tx *sql.Tx, run ProjectRun, next, kind string, payload any) (ProjectRun, error) {
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `UPDATE public.runs
		SET state = $3, revision = revision + 1, last_seq = last_seq + 1
		WHERE project_id = $1 AND id = $2 RETURNING `+runFields, run.ProjectID, run.ID, next))
	if err != nil {
		return ProjectRun{}, err
	}
	return run, appendRunEvent(ctx, tx, run, kind, payload)
}

// InterruptRunAttempt records the shutdown of a local file-only attempt. No
// external side effect needs reconciliation, and a future attempt gets a new id.
func (s *AegissStore) InterruptRunAttempt(ctx context.Context, claim StepAttempt) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+`
		FROM public.runs WHERE project_id = $1 AND id = $2 FOR UPDATE`, claim.Run.ProjectID, claim.Run.ID))
	if err != nil {
		return err
	}
	changed, err := tx.ExecContext(ctx, `UPDATE public.run_attempts
		SET state = 'interrupted', receipt = '{"reason":"execution interrupted"}'
		WHERE project_id = $1 AND run_id = $2 AND id = $3 AND state = 'running' AND effect = 'file'`, run.ProjectID, run.ID, claim.ID)
	if err != nil {
		return err
	}
	if n, _ := changed.RowsAffected(); n == 1 {
		if _, err := tx.ExecContext(ctx, `UPDATE public.run_steps SET state = 'pending',
			attempt_count = GREATEST(0,attempt_count - 1)
			WHERE project_id = $1 AND run_id = $2 AND step_key = $3`, run.ProjectID, run.ID, claim.Step.Key); err != nil {
			return err
		}
		if _, err := transitionRun(ctx, tx, run, run.State, "step.interrupted", map[string]string{"step": claim.Step.Key}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *AegissStore) GetRunArtifact(ctx context.Context, project, run int64, name string) (RunArtifact, error) {
	artifact := RunArtifact{Name: name}
	err := s.pool.QueryRowContext(ctx, `SELECT a.attempt_id,a.sha256,a.size_bytes,t.step_key,coalesce(a.storage_run_id,0),coalesce(a.storage_attempt_id,0)
		FROM public.run_artifacts a JOIN public.run_attempts t ON (t.project_id,t.run_id,t.id)=(a.project_id,a.run_id,a.attempt_id)
		WHERE a.project_id=$1 AND a.run_id=$2 AND a.name=$3`, project, run, name).
		Scan(&artifact.AttemptID, &artifact.SHA256, &artifact.Size, &artifact.StepKey, &artifact.StorageRun, &artifact.StorageAttempt)
	return artifact, err
}

func (s *AegissStore) ListRunArtifacts(ctx context.Context, project, run int64) ([]RunArtifact, error) {
	if _, err := s.GetProjectRun(ctx, project, run); err != nil {
		return nil, err
	}
	return listRunArtifacts(ctx, s.pool, project, run)
}

func listRunArtifacts(ctx context.Context, source interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, project, run int64) ([]RunArtifact, error) {
	rows, err := source.QueryContext(ctx, `SELECT a.name,a.attempt_id,a.sha256,a.size_bytes,s.step_key,coalesce(a.storage_run_id,0),coalesce(a.storage_attempt_id,0) FROM public.run_artifacts a
		JOIN public.run_attempts s ON (s.project_id,s.run_id,s.id)=(a.project_id,a.run_id,a.attempt_id)
		WHERE a.project_id = $1 AND a.run_id = $2 ORDER BY a.name`, project, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	artifacts := []RunArtifact{}
	for rows.Next() {
		var artifact RunArtifact
		if err := rows.Scan(&artifact.Name, &artifact.AttemptID, &artifact.SHA256, &artifact.Size, &artifact.StepKey, &artifact.StorageRun, &artifact.StorageAttempt); err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	return artifacts, rows.Err()
}

func ArtifactPath(project, run int64, artifact RunArtifact) string {
	if artifact.StorageRun != 0 {
		run, artifact.AttemptID = artifact.StorageRun, artifact.StorageAttempt
	}
	return fmt.Sprintf("projects/%d/runs/%d/attempts/%d/out/%s", project, run, artifact.AttemptID, artifact.Name)
}
