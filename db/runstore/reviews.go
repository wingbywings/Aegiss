package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/wingbywings/Aegiss/internal/evaluation"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

type EvidencePackage struct {
	ReworkMode    string               `json:"rework_mode,omitempty"`
	ID            int64                `json:"id,string"`
	Digest        string               `json:"sha256"`
	Evidence      evaluation.Evidence  `json:"evidence"`
	Policy        evaluation.Policy    `json:"policy"`
	Verdicts      []evaluation.Verdict `json:"verdicts"`
	ProgramPassed bool                 `json:"program_passed"`
	JudgesPassed  bool                 `json:"judges_passed"`
	Review        string               `json:"review,omitempty"`
	Note          string               `json:"note,omitempty"`
}

const packageFields = "p.id,p.digest,p.evidence,p.policy,p.verdicts,p.program_passed,p.judges_passed"
const packageReview = ` FROM public.evidence_packages p LEFT JOIN public.evaluation_reviews r
	ON (r.project_id,r.run_id,r.package_id)=(p.project_id,p.run_id,p.id) `

func scanEvidence(row aegissScanner) (EvidencePackage, error) {
	var result EvidencePackage
	var evidence, policy, verdicts []byte
	err := row.Scan(&result.ID, &result.Digest, &evidence, &policy, &verdicts, &result.ProgramPassed, &result.JudgesPassed, &result.Review, &result.Note)
	if err != nil {
		return result, err
	}
	err = errors.Join(json.Unmarshal(evidence, &result.Evidence), json.Unmarshal(policy, &result.Policy), json.Unmarshal(verdicts, &result.Verdicts))
	return result, err
}

func (s *AegissStore) ListEvidence(ctx context.Context, project, run int64) ([]EvidencePackage, error) {
	current, err := s.GetProjectRun(ctx, project, run)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+packageFields+`,coalesce(r.decision,''),coalesce(r.note,'')`+packageReview+
		`WHERE p.project_id=$1 AND p.run_id=$2 ORDER BY p.id DESC LIMIT 20`, project, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []EvidencePackage{}
	for rows.Next() {
		item, err := scanEvidence(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(items) > 0 && items[0].Review == "" && current.Generation == items[0].Evidence.Generation && current.State == "awaiting_input" {
		items[0].ReworkMode = "fixed"
		if current.Mode == "auto" || current.Mode == "objective" {
			def, err := s.RunDefinition(ctx, current)
			if err != nil {
				return nil, err
			}
			if def.CanReplan() {
				items[0].ReworkMode = "planner"
				if current.Round >= MaxRounds {
					items[0].ReworkMode = "limit"
				}
			}
		}
	}
	return items, nil
}

func (s *AegissStore) RunDefinition(ctx context.Context, run ProjectRun) (taskplan.Definition, error) {
	return readRunDefinition(ctx, s.pool, run)
}

func (s *AegissStore) PublishEvidence(ctx context.Context, claim ProjectRun, evidence evaluation.Evidence,
	policy evaluation.Policy, verdicts []evaluation.Verdict) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs
		WHERE project_id=$1 AND id=$2 AND generation=$3 AND revision=$4 AND state='evaluating'
		AND plan_lease_until>clock_timestamp() FOR UPDATE`, claim.ProjectID, claim.ID, claim.Generation, claim.Revision))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	if err != nil {
		return err
	}
	if evidence.Project != run.ProjectID || evidence.Run != run.ID || evidence.Generation != run.Generation || evidence.TaskRevision != run.TaskRevision {
		return ErrAegissStale
	}
	var uncertain bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.run_attempts
		WHERE project_id=$1 AND run_id=$2 AND effect='external' AND state IN ('running','unknown'))`, run.ProjectID, run.ID).Scan(&uncertain); err != nil {
		return err
	}
	if uncertain {
		evidence.Checks = append(evidence.Checks, evaluation.Check{Key: "external_receipts_resolved", Reason: "external_reconciliation_required"})
	}
	if err := finishPlanningSessions(ctx, tx, RunPlanning{Run: run}, true); err != nil {
		return err
	}
	digest, err := evidence.Digest()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	rc, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	js, err := json.Marshal(verdicts)
	if err != nil {
		return err
	}
	program, judges := evidence.Passed(), evaluation.JudgesPassed(policy.Judge, verdicts)
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO public.evidence_packages(project_id,run_id,generation,digest,evidence,policy,verdicts,program_passed,judges_passed)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`, run.ProjectID, run.ID, run.Generation, digest, raw, rc, js, program, judges).Scan(&id)
	if err != nil {
		return err
	}
	if gap := reviewGap(evidence, verdicts); gap != "" && !uncertain {
		queued, err := queueFeedback(ctx, tx, run, gap, true)
		if err != nil {
			return err
		}
		if queued {
			return tx.Commit()
		}
	}
	next, kind := "completed", "run.completed"
	if !program || !judges {
		next, kind = "awaiting_input", "run.review_needed"
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.runs SET plan_lease_until=NULL WHERE project_id=$1 AND id=$2`, run.ProjectID, run.ID); err != nil {
		return err
	}
	run, err = transitionRun(ctx, tx, run, next, kind, map[string]any{"state": next, "package_id": fmt.Sprint(id), "sha256": digest})
	if err != nil {
		return err
	}
	if next == "completed" {
		if err := publishUpstreamCompletion(ctx, tx, run); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type ReviewDecision struct {
	Evidence string  `json:"evidence_sha256"`
	Action   string  `json:"action"`
	Note     string  `json:"note"`
	Step     string  `json:"step,omitempty"`
	Text     *string `json:"text,omitempty"`
}

func (s *AegissStore) ReviewEvidence(ctx context.Context, project, id, revision int64, key string,
	decision ReviewDecision) (ProjectRun, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ProjectRun{}, err
	}
	defer tx.Rollback()
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id))
	if err != nil {
		return run, err
	}
	hash, err := json.Marshal(struct {
		Revision int64
		ReviewDecision
	}{revision, decision})
	if err != nil {
		return run, err
	}
	request := aegissRequest{project: &project, action: fmt.Sprintf("review-evidence:%d", id), key: key, hash: sha256.Sum256(hash)}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return run, err
	}
	if prior != 0 {
		return run, nil
	}
	if run.Revision != revision {
		return run, ErrAegissStale
	}
	if run.State != "awaiting_input" {
		return run, ErrAegissConflict
	}
	result, err := scanEvidence(tx.QueryRowContext(ctx, `SELECT `+packageFields+`,coalesce(r.decision,''),coalesce(r.note,'')`+packageReview+
		`WHERE p.project_id=$1 AND p.run_id=$2 AND p.generation=$3`, project, id, run.Generation))
	if err != nil {
		return run, err
	}
	if result.Digest != decision.Evidence || result.Review != "" {
		return run, ErrAegissStale
	}
	var replanned bool
	switch decision.Action {
	case "rework":
		if decision.Step == "" && decision.Text == nil && (run.Mode == "auto" || run.Mode == "objective") {
			def, err := readRunDefinition(ctx, tx, run)
			if err != nil {
				return run, err
			}
			if def.CanReplan() {
				replanned, err = queueFeedback(ctx, tx, run, "owner_rework: "+decision.Note, true)
				if err != nil {
					return run, err
				}
				if !replanned {
					return run, ErrAegissConflict
				}
			}
		}
		if !replanned {
			if err := reworkEvidence(ctx, tx, run, decision); err != nil {
				return run, err
			}
		}
	default:
		if decision.Action != "reject" {
			return run, ErrAegissConflict
		}
	}
	var review int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO public.evaluation_reviews(project_id,run_id,package_id,decision,note)
		VALUES($1,$2,$3,$4,$5) RETURNING id`, project, id, result.ID, decision.Action, decision.Note).Scan(&review); err != nil {
		return run, err
	}
	next, kind := "failed", "run.review_rejected"
	if decision.Action == "rework" {
		next, kind = "running", "run.rework"
	}
	if replanned {
		run, err = scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id=$1 AND id=$2`, project, id))
	} else {
		run, err = transitionRun(ctx, tx, run, next, kind, map[string]string{"state": next, "package_id": fmt.Sprint(result.ID), "decision": decision.Action})
	}
	if err != nil {
		return run, err
	}
	if err := request.complete(ctx, tx, review); err != nil {
		return run, err
	}
	return run, tx.Commit()
}

func readRunDefinition(ctx context.Context, tx interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, run ProjectRun) (taskplan.Definition, error) {
	var raw []byte
	var def taskplan.Definition
	if err := tx.QueryRowContext(ctx, `SELECT definition FROM public.task_revisions WHERE project_id=$1 AND task_id=$2 AND revision=$3`, run.ProjectID, run.TaskID, run.TaskRevision).Scan(&raw); err != nil {
		return def, err
	}
	err := json.Unmarshal(raw, &def)
	return def, err
}

func reworkEvidence(ctx context.Context, tx *sql.Tx, run ProjectRun, decision ReviewDecision) error {
	// Allow one owner-directed revision of file-only work. The original attempt
	// files and evidence package remain immutable and can be inspected afterward.
	var count int
	var external bool
	err := tx.QueryRowContext(ctx, `SELECT review_reworks,EXISTS(SELECT 1 FROM public.run_attempts
		WHERE project_id=$1 AND run_id=$2 AND effect<>'file') FROM public.runs WHERE project_id=$1 AND id=$2`, run.ProjectID, run.ID).Scan(&count, &external)
	if err != nil {
		return err
	}
	if count != 0 || external {
		return ErrAegissConflict
	}
	if decision.Step != "" {
		var raw []byte
		err := tx.QueryRowContext(ctx, `SELECT spec FROM public.run_steps WHERE project_id=$1 AND run_id=$2 AND NOT retired AND step_key=$3`,
			run.ProjectID, run.ID, decision.Step).Scan(&raw)
		if err != nil {
			return err
		}
		if decision.Text != nil {
			var step taskplan.Step
			if err := json.Unmarshal(raw, &step); err != nil {
				return err
			}
			if step.Operation != "write_text" || len(*decision.Text) > taskplan.MaxBytes {
				return ErrAegissConflict
			}
			step.Text = *decision.Text
			raw, err = json.Marshal(step)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE public.run_steps SET spec=$4
				WHERE project_id=$1 AND run_id=$2 AND step_key=$3`, run.ProjectID, run.ID, decision.Step, raw); err != nil {
				return err
			}
		}
	}
	_, err = tx.ExecContext(ctx, `WITH RECURSIVE affected(step_key) AS (
		SELECT step_key FROM public.run_steps WHERE project_id=$1 AND run_id=$2 AND NOT retired AND ($3='' OR step_key=$3)
		UNION SELECT d.step_key FROM public.run_step_dependencies d JOIN affected a ON d.prerequisite=a.step_key
			WHERE d.project_id=$1 AND d.run_id=$2
	), detached AS (
		DELETE FROM public.run_artifacts a USING public.run_attempts t
		WHERE (a.project_id,a.run_id,a.attempt_id)=(t.project_id,t.run_id,t.id)
			AND a.project_id=$1 AND a.run_id=$2 AND t.step_key IN (SELECT step_key FROM affected)
	) UPDATE public.run_steps SET state='pending',attempt_count=0 WHERE project_id=$1 AND run_id=$2 AND step_key IN (SELECT step_key FROM affected)`,
		run.ProjectID, run.ID, decision.Step)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.runs SET generation=generation+1,review_reworks=review_reworks+1
		WHERE project_id=$1 AND id=$2`, run.ProjectID, run.ID)
	return err
}

func (s *AegissStore) EvidenceByID(ctx context.Context, project, run, id int64) (EvidencePackage, error) {
	return scanEvidence(s.pool.QueryRowContext(ctx, `SELECT `+packageFields+`,coalesce(r.decision,''),coalesce(r.note,'')`+packageReview+
		`WHERE p.project_id=$1 AND p.run_id=$2 AND p.id=$3`, project, run, id))
}
