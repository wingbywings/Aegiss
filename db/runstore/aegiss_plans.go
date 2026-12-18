package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

type RunPlanning struct {
	WorkerDrafts   json.RawMessage `json:"-"`
	ReviewExisting bool
	// A resumed stall must not replay the same rejected answer. A lease
	// reclaim without a new stall keeps its old call keys.
	RetrySeq   int64
	Prior      []taskplan.Step
	More       bool
	Run        ProjectRun
	Definition taskplan.Definition
	Session    AgentSession
	Profile    RunPlannerProfile
}

func (s *AegissStore) ClaimRunPlanning(ctx context.Context) (RunPlanning, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return RunPlanning{}, err
	}
	defer tx.Rollback()
	var capacity int
	if err := tx.QueryRowContext(ctx, `SELECT max_running FROM public.task_preferences WHERE id=1 FOR UPDATE`).Scan(&capacity); err != nil {
		return RunPlanning{}, err
	}
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `
  WITH next AS (
			SELECT id FROM public.runs WHERE (state = 'queued' AND ($1::int=0 OR (SELECT count(*) FROM public.runs WHERE state IN ('planning','running','evaluating'))<$1)) OR
				(state = 'planning' AND plan_lease_until <= clock_timestamp())
			ORDER BY plan_round,id FOR UPDATE SKIP LOCKED LIMIT 1
		)
		UPDATE public.runs SET started_work_at=coalesce(started_work_at,clock_timestamp()), state = 'planning', revision = revision + 1, last_seq = last_seq + 1,
			plan_lease_until = clock_timestamp() + interval '45 seconds'
		WHERE id = (SELECT id FROM next) RETURNING `+runFields, capacity))
	if err != nil {
		return RunPlanning{}, err
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT definition FROM public.task_revisions
		WHERE project_id = $1 AND task_id = $2 AND revision = $3`,
		run.ProjectID, run.TaskID, run.TaskRevision).Scan(&raw); err != nil {
		return RunPlanning{}, err
	}
	claim := RunPlanning{Run: run}
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(seq),0) FROM public.run_events WHERE project_id=$1 AND run_id=$2 AND kind='run.waiting' AND payload->>'kind'='stalled'`, run.ProjectID, run.ID).Scan(&claim.RetrySeq); err != nil {
		return RunPlanning{}, err
	}
	claim.Profile, err = readRunPlannerProfile(ctx, tx, run.ProjectID, run.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RunPlanning{}, err
	}
	if err := json.Unmarshal(raw, &claim.Definition); err != nil {
		// Legacy drafts can contain opaque criteria. Preserve the ability to
		// claim and block those drafts rather than starving later queue rows.
		claim.Definition = taskplan.Definition{}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.agent_sessions SET state='interrupted', ended_at=clock_timestamp()
		WHERE project_id=$1 AND run_id=$2 AND attempt_id IS NULL AND path<>'main' AND state='active'`, run.ProjectID, run.ID); err != nil {
		return RunPlanning{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.agent_proposals SET state='discarded'
		WHERE project_id=$1 AND run_id=$2 AND state='proposed'`, run.ProjectID, run.ID); err != nil {
		return RunPlanning{}, err
	}
	scope := sessionScope{Inputs: claim.Definition.Inputs, Outputs: claim.Definition.Outputs, Entities: claim.Definition.ContextEntities}
	root, err := insertAgentSession(ctx, tx, run, 0, 0, claim.Definition.PlannerRole, "planner", "planner", 0, scope)
	if errors.Is(err, sql.ErrNoRows) && claim.Definition.PlannerRole != "" {
		root, err = insertAgentSession(ctx, tx, run, 0, 0, "", "planner", "planner", 0, scope)
	}
	if err != nil {
		return RunPlanning{}, err
	}
	claim.Session = root

	if err := appendRunEvent(ctx, tx, run, "run.planning", map[string]any{"state": run.State, "round": run.Round + 1, "feedback": run.Feedback}); err != nil {
		return RunPlanning{}, err
	}
	return claim, tx.Commit()
}

func (s *AegissStore) FinishRunPlanning(ctx context.Context, claim RunPlanning, steps []taskplan.Step, reason string) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	next := "running"
	if reason != "" {
		next = "blocked"
	} else {
		def := claim.Definition
		if claim.More {
			def.Outputs = nil
			def.Criteria = nil
		}
		if claim.ReviewExisting {
			if !def.OpenGoal() || claim.More || claim.Run.Feedback != "intermediate_results_ready" || len(def.Outputs) > 0 || len(claim.Prior) != 1 || len(steps) != 1 || steps[0].Operation != "write_text" {
				return ErrAegissConflict
			}
			next = "evaluating"
		} else if len(steps) <= len(claim.Prior) {
			return ErrAegissConflict
		}
		steps, err = taskplan.ValidateCombined(def, steps)
		if err != nil {
			return err
		}
	}
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `
		UPDATE public.runs SET state = $5, revision = revision + 1, last_seq = last_seq + 1, plan_lease_until = NULL,plan_round=plan_round+CASE WHEN $5='running' THEN 1 ELSE 0 END,more_work=$6,feedback=CASE WHEN $5 IN ('running','evaluating') THEN '' ELSE feedback END
 WHERE project_id = $1 AND id = $2 AND generation = $3 AND revision = $4 AND state = 'planning'
			AND plan_lease_until > clock_timestamp() RETURNING `+runFields,
		claim.Run.ProjectID, claim.Run.ID, claim.Run.Generation, claim.Run.Revision, next, claim.More))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	if err != nil {
		return err
	}
	if err := finishPlanningSessions(ctx, tx, claim, reason == ""); err != nil {
		return err
	}

	if next == "evaluating" {
		// The file was already written. Only promote a single completed, local
		// text result for verification. No new file attempt or implicit acceptance.
		result, err := tx.ExecContext(ctx, `UPDATE public.run_steps st SET intermediate=false
   WHERE st.project_id=$1 AND st.run_id=$2 AND st.step_key=$3 AND NOT st.retired AND st.intermediate
   AND st.state='succeeded' AND st.spec->>'operation'='write_text'
   AND NOT EXISTS(SELECT 1 FROM public.run_steps other WHERE other.project_id=$1 AND other.run_id=$2 AND NOT other.retired AND other.step_key<>$3)
   AND EXISTS(SELECT 1 FROM public.run_attempts a JOIN public.run_artifacts f ON (a.project_id,a.run_id,a.id)=(f.project_id,f.run_id,f.attempt_id)
   WHERE a.project_id=$1 AND a.run_id=$2 AND a.step_key=$3 AND a.effect='file' AND a.state='succeeded')`, run.ProjectID, run.ID, steps[0].Key)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return ErrAegissConflict
		}
	}
	if reason == "" {
		steps = steps[len(claim.Prior):]
		if run.Round > 1 && len(steps) > 0 {
			if err := namespaceDelta(ctx, tx, run, steps); err != nil {
				return err
			}
		}
	}
	if err := writeRunPlan(ctx, tx, run, steps); err != nil {
		return err
	}
	if err := appendRunEvent(ctx, tx, run, "run.plan_resolved", map[string]any{
		"state": run.State, "steps": len(steps), "reason": reason, "round": run.Round, "more_work": run.More,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

// Keep all previous attempts addressable even when a model reuses a key.
func namespaceDelta(ctx context.Context, tx *sql.Tx, run ProjectRun, steps []taskplan.Step) error {
	rows, err := tx.QueryContext(ctx, `SELECT step_key FROM public.run_steps WHERE project_id=$1 AND run_id=$2`, run.ProjectID, run.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	used := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return err
		}
		used[key] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	names := map[string]string{}
	n := 0
	for _, s := range steps {
		var name string
		for {
			n++
			name = fmt.Sprintf("r%d.%d", run.Round, n)
			if !used[name] {
				break
			}
		}
		names[s.Key] = name
	}
	for i, s := range steps {
		steps[i].Key = names[s.Key]
		for j, d := range s.After {
			if name, ok := names[d]; ok {
				steps[i].After[j] = name
			}
		}
	}
	return nil
}

func writeRunPlan(ctx context.Context, tx *sql.Tx, run ProjectRun, steps []taskplan.Step) error {
	var offset int
	if run.Round > 1 {
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(position)+1,0) FROM public.run_steps WHERE project_id=$1 AND run_id=$2`, run.ProjectID, run.ID).Scan(&offset); err != nil {
			return err
		}
	}
	for i, step := range steps {
		raw, err := json.Marshal(step)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO public.run_steps(project_id,run_id,step_key,position,spec,intermediate)
			VALUES ($1,$2,$3,$4,$5,$6)`, run.ProjectID, run.ID, step.Key, offset+i, raw, run.More); err != nil {
			return err
		}
	}
	for _, step := range steps {
		for _, dependency := range step.After {
			if _, err := tx.ExecContext(ctx, `INSERT INTO public.run_step_dependencies(project_id,run_id,step_key,prerequisite)
				VALUES ($1,$2,$3,$4)`, run.ProjectID, run.ID, step.Key, dependency); err != nil {
				return err
			}
		}
	}
	return nil
}

type PlannedStep struct {
	taskplan.Step
	State        string `json:"state"`
	Intermediate bool   `json:"intermediate,omitempty"`
}

func (s *AegissStore) ListRunPlan(ctx context.Context, project, id int64) ([]PlannedStep, error) {
	if _, err := s.GetProjectRun(ctx, project, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT spec,state,intermediate FROM public.run_steps
		WHERE project_id = $1 AND run_id = $2 AND NOT retired ORDER BY position`, project, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	steps := []PlannedStep{}
	for rows.Next() {
		var step PlannedStep
		var raw []byte
		if err := rows.Scan(&raw, &step.State, &step.Intermediate); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &step.Step); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, rows.Err()
}
