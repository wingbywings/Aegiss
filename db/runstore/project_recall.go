package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
)

// ProjectDelivery is an index entry. Only the execution layer reads the
// corresponding verified file. Never read prompts, private notes or uploads.
type ProjectDelivery struct {
	Task, Run         int64
	Goal, Description string
	Confirmed         bool
	File              RunArtifact
}

// The latest evidence package is the source of project knowledge. Deriving
// the index from live files makes rejection, replacement and deletion effective
// without having to invalidate a separate copy of the document.
func (s *AegissStore) ProjectDeliveries(ctx context.Context, current ProjectRun, ids []int64) ([]ProjectDelivery, error) {
	if current.ProjectID <= 0 || current.ID <= 0 {
		return nil, ErrAegissConflict
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT r.task_id,r.id, v.definition->>'goal',coalesce(v.definition->>'description',''),
 r.state='completed', a.name,a.attempt_id,a.sha256,a.size_bytes,t.step_key
 FROM public.runs current_run
 JOIN public.runs r ON r.project_id=current_run.project_id AND r.task_id<>current_run.task_id
 JOIN public.tasks task ON (task.project_id,task.id)=(r.project_id,r.task_id)
 JOIN public.task_revisions v ON (v.project_id,v.task_id,v.revision)=(r.project_id,r.task_id,r.task_revision)
 JOIN LATERAL (SELECT p.id,p.program_passed,p.judges_passed,p.evidence FROM public.evidence_packages p
 WHERE p.project_id=r.project_id AND p.run_id=r.id ORDER BY p.id DESC LIMIT 1) e ON true
 LEFT JOIN public.evaluation_reviews rev ON (rev.project_id,rev.run_id,rev.package_id)=(r.project_id,r.id,e.id)
 JOIN public.run_artifacts a ON (a.project_id,a.run_id)=(r.project_id,r.id)
 JOIN public.run_attempts t ON (t.project_id,t.run_id,t.id)=(a.project_id,a.run_id,a.attempt_id)
 JOIN public.run_steps st ON (st.project_id,st.run_id,st.step_key)=(t.project_id,t.run_id,t.step_key)
 WHERE current_run.project_id=$1 AND current_run.id=$2 AND r.project_id=$1 AND task.deleted_at IS NULL
 AND (coalesce(cardinality($3::bigint[]),0)=0 OR r.task_id=ANY($3))
 AND r.state IN ('completed','awaiting_approval','paused') AND coalesce(rev.decision,'') NOT IN ('reject','rework')
 AND e.program_passed AND e.judges_passed
 AND (r.state='completed' OR e.evidence->'checks' @> '[{"key":"goal:goal","passed":true}]')
 AND NOT st.retired AND NOT st.intermediate AND st.state='succeeded' AND st.spec->>'operation'='write_text'
 AND t.state='succeeded' AND t.effect='file' AND a.storage_run_id IS NULL
 AND a.size_bytes BETWEEN 1 AND 49152 AND lower(a.name) ~ '^[a-z0-9][a-z0-9_.-]*[.](md|txt|csv|json)$'
 AND (NOT (v.definition ? 'outputs') OR v.definition->'outputs' ? a.name)
 AND e.evidence->'artifacts' @> jsonb_build_array(jsonb_build_object('id','artifact:'||a.name,'sha256',a.sha256,'attempt_id',a.attempt_id::text))
 ORDER BY r.id DESC, a.name LIMIT 100`, current.ProjectID, current.ID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProjectDelivery
	for rows.Next() {
		var d ProjectDelivery
		if err := rows.Scan(&d.Task, &d.Run, &d.Goal, &d.Description, &d.Confirmed, &d.File.Name, &d.File.AttemptID, &d.File.SHA256, &d.File.Size, &d.File.StepKey); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Save only redacted public excerpts and project-local pointers. Do not copy
// other tasks' file bodies into a second ledger.
func (s *AegissStore) PinResearch(ctx context.Context, claim RunPlanning, raw json.RawMessage) error {
	if !json.Valid(raw) || len(raw) > 48<<10 {
		return ErrAegissConflict
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockPlanningClaim(ctx, tx, claim); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE public.agent_sessions SET snapshot=jsonb_set(snapshot,'{research}', $5::jsonb)
 WHERE project_id=$1 AND run_id=$2 AND id=$3 AND claim_revision=$4 AND path='planner' AND state='active'`, claim.Run.ProjectID, claim.Run.ID, claim.Session.ID, claim.Run.Revision, raw)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrAegissStale
	}
	return tx.Commit()
}

func (s *AegissStore) PinnedResearch(ctx context.Context, run ProjectRun) (json.RawMessage, error) {
	var data []byte
	err := s.pool.QueryRowContext(ctx, `SELECT snapshot->'research' FROM public.agent_sessions WHERE project_id=$1 AND run_id=$2 AND path='planner' AND state='completed' ORDER BY claim_revision DESC LIMIT 1`, run.ProjectID, run.ID).Scan(&data)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return data, err
}

// Only plain owner messages in this run's current main segment can grant a
// page read. Attachment excerpts, other agents and review text cannot.
func (s *AegissStore) OwnerPageMessages(ctx context.Context, run ProjectRun) ([]string, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT m.body FROM public.agent_messages m
 JOIN public.agent_sessions a ON (a.project_id,a.run_id,a.id)=(m.project_id,m.run_id,m.recipient_id)
 WHERE m.project_id=$1 AND m.run_id=$2 AND m.sender_id IS NULL AND m.attachment_id IS NULL
 AND a.path='main' AND m.expires_at>clock_timestamp() AND m.body ILIKE '%https://%'
 ORDER BY m.id DESC LIMIT 8`, run.ProjectID, run.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var messages []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		messages = append(messages, body)
	}
	return messages, rows.Err()
}
