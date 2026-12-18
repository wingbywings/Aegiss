package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/wingbywings/Aegiss/internal/policy"
)

type ProjectUpload struct {
	ID     int64  `json:"id,string"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size_bytes"`
	Name   string `json:"name,omitempty"`
}

func (s *AegissStore) RegisterUpload(ctx context.Context, project int64, path, sha string, size int64) (ProjectUpload, error) {
	return s.RegisterNamedUpload(ctx, project, path, sha, size, "")
}

func (s *AegissStore) RegisterNamedUpload(ctx context.Context, project int64, path, sha string, size int64, name string) (ProjectUpload, error) {
	upload := ProjectUpload{SHA256: sha, Size: size, Name: name}
	err := s.pool.QueryRowContext(ctx, `
		INSERT INTO public.uploads(project_id,path,sha256,size_bytes,display_name)
		SELECT id,$2,$3,$4,$5 FROM public.projects WHERE id = $1 RETURNING id
	`, project, path, sha, size, name).Scan(&upload.ID)
	return upload, err
}

func (s *AegissStore) ListProjectRuns(ctx context.Context, project, task, after int64, limit int) ([]ProjectRun, error) {
	if task == 0 {
		if _, err := s.GetProject(ctx, project); err != nil {
			return nil, err
		}
	} else if _, err := s.GetProjectTask(ctx, project, task); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `
		SELECT `+runFields+` FROM public.runs
		WHERE project_id = $1 AND ($2::bigint=0 OR task_id = $2) AND id > $3 ORDER BY id LIMIT $4
	`, project, task, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []ProjectRun{}
	for rows.Next() {
		run, err := scanProjectRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

type RunEvent struct {
	ID       int64           `json:"event_id,string"`
	Seq      int64           `json:"seq"`
	Revision int64           `json:"revision"`
	At       time.Time       `json:"at"`
	Kind     string          `json:"-"`
	Payload  json.RawMessage `json:"payload"`
}

func (s *AegissStore) RunEvents(ctx context.Context, project, run, after int64, limit int) ([]RunEvent, error) {
	rows, err := s.pool.QueryContext(ctx, `
		SELECT id,seq,revision,created_at,kind,payload FROM public.run_events
		WHERE project_id = $1 AND run_id = $2 AND seq > $3 ORDER BY seq LIMIT $4
	`, project, run, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []RunEvent{}
	for rows.Next() {
		var e RunEvent
		if err := rows.Scan(&e.ID, &e.Seq, &e.Revision, &e.At, &e.Kind, &e.Payload); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

// ControlQueuedRun authorizes and applies the transition under the same run
// and policy locks. Replays return the result already recorded for the request.
func (s *AegissStore) ControlQueuedRun(ctx context.Context, project, id int64, c RunControl) (ProjectRun, error) {
	if !c.Valid() {
		return ProjectRun{}, ErrAegissConflict
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ProjectRun{}, err
	}
	defer tx.Rollback()
	run, err := controlQueuedRunTx(ctx, tx, project, id, c)
	if err != nil {
		return ProjectRun{}, err
	}
	if commitErr := tx.Commit(); commitErr != nil {
		return ProjectRun{}, commitErr
	}
	return run, err
}

func controlQueuedRunTx(ctx context.Context, tx *sql.Tx, project, id int64, c RunControl) (ProjectRun, error) {
	p, run, err := lockRunControl(ctx, tx, project, id)
	if err != nil {
		return ProjectRun{}, err
	}
	op, err := getControlOperation(ctx, tx, run, c.Key)
	switch {
	case err == nil:
		if err := validateControlReplay(op, c); err != nil {
			return ProjectRun{}, err
		}
		if op.State == "applied" {
			var replay ProjectRun
			err := json.Unmarshal(op.result, &replay)
			return replay, err
		}
		// Never convert an old pending request into an applied operation.
		return ProjectRun{}, ErrControlDenied
	case errors.Is(err, sql.ErrNoRows):
		old, err := recordedControl(ctx, tx, run, c)
		if err != nil {
			return ProjectRun{}, err
		}
		if old {
			return run, nil
		}
	default:
		return ProjectRun{}, err
	}
	if run.Revision != c.Revision {
		return ProjectRun{}, ErrAegissStale
	}
	if c.Action == "resume" || c.Action == "cancel" {
		held, err := activeTakeover(ctx, tx, run)
		if err != nil {
			return ProjectRun{}, err
		}
		if held {
			return ProjectRun{}, ErrAegissConflict
		}
	}

	decision := p.evaluate(run, c)
	if decision.Effect != policy.Allow {
		return ProjectRun{}, ErrControlDenied
	}
	var uncertainOperation bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.run_attempts
		WHERE project_id = $1 AND run_id = $2 AND state IN ('running','unknown') AND effect = 'external'
		AND ($3<>'cancel' OR state='running' OR NOT (coalesce(receipt,'{}'::jsonb) ? 'manual_reconciliation')))`,
		project, id, c.Action).Scan(&uncertainOperation); err != nil {
		return ProjectRun{}, err
	}
	if uncertainOperation {
		return ProjectRun{}, ErrAegissConflict
	}
	next := ""
	switch c.Action {
	case "pause":
		if run.State == "queued" || run.State == "planning" || run.State == "running" || run.State == "evaluating" || run.State == "waiting" || run.State == "awaiting_approval" || run.State == "awaiting_input" {
			next = "paused"
		}
	case "resume":
		if run.State == "paused" || run.State == "blocked" || run.State == "waiting" {
			var count, unfinished int
			if err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE state <> 'succeeded')
				FROM public.run_steps WHERE project_id = $1 AND run_id = $2 AND NOT retired`, project, id).Scan(&count, &unfinished); err != nil {
				return ProjectRun{}, err
			}
			next = "queued"
			if count > 0 && run.Feedback == "" {
				next = "running"
				if unfinished == 0 {
					next = "evaluating"
				}
			}
		}
	case "cancel":
		if run.State == "queued" || run.State == "planning" || run.State == "running" || run.State == "evaluating" || run.State == "paused" || run.State == "blocked" || run.State == "waiting" || run.State == "awaiting_input" || run.State == "awaiting_approval" {
			next = "cancelled"
		}
	}
	if next == "" {
		return ProjectRun{}, ErrAegissConflict
	}

	// Resuming a materialized plan bypasses the planner queue. Serialize
	// admission with planning claims so it cannot exceed the same limit.
	if c.Action == "resume" && next != "queued" {
		var limit int
		if err := tx.QueryRowContext(ctx, "SELECT max_running FROM public.task_preferences WHERE id=1 FOR UPDATE").Scan(&limit); err != nil {
			return ProjectRun{}, err
		}
		if limit > 0 {
			var active int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM public.runs WHERE state IN ('planning','running','evaluating')").Scan(&active); err != nil {
				return ProjectRun{}, err
			}
			if active >= limit {
				return ProjectRun{}, ErrAegissConflict
			}
		}
	}
	run, err = scanProjectRun(tx.QueryRowContext(ctx, `
		UPDATE public.runs SET state = $3, started_work_at=CASE WHEN $4='resume' THEN now() ELSE started_work_at END,
 window_end=CASE WHEN $4='resume' AND window_end<=now() THEN NULL ELSE window_end END, plan_lease_until = NULL, generation = generation + 1, revision = revision + 1, last_seq = last_seq + 1
		WHERE project_id = $1 AND id = $2 RETURNING `+runFields, project, id, next, c.Action))
	if err != nil {
		return ProjectRun{}, err
	}
	if next == "paused" || next == "cancelled" {
		if _, err := tx.ExecContext(ctx, `WITH interrupted AS (
			UPDATE public.run_attempts SET state = 'interrupted', receipt = '{"reason":"run control"}'
			WHERE project_id = $1 AND run_id = $2 AND state = 'running' AND effect = 'file' RETURNING step_key
		)
		UPDATE public.run_steps SET state = 'pending', attempt_count = GREATEST(0,attempt_count - 1)
		WHERE project_id = $1 AND run_id = $2 AND step_key IN (SELECT step_key FROM interrupted)`, project, id); err != nil {
			return ProjectRun{}, err
		}
	}
	if next == "queued" || next == "cancelled" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM public.run_waits WHERE project_id=$1 AND run_id=$2`, project, id); err != nil {
			return ProjectRun{}, err
		}
	}
	if next == "paused" || next == "cancelled" {
		if _, err := tx.ExecContext(ctx, `UPDATE public.agent_sessions SET state='interrupted',ended_at=clock_timestamp()
			WHERE project_id=$1 AND run_id=$2 AND attempt_id IS NULL AND path<>'main' AND state='active'`, project, id); err != nil {
			return ProjectRun{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE public.agent_proposals SET state='discarded' WHERE project_id=$1 AND run_id=$2 AND state='proposed'`, project, id); err != nil {
			return ProjectRun{}, err
		}
	}

	if err := appendRunEvent(ctx, tx, run, "run.state_changed", map[string]string{"state": next, "reason": c.Reason}); err != nil {
		return ProjectRun{}, err
	}
	if err := recordAppliedControl(ctx, tx, run, p, c); err != nil {
		return ProjectRun{}, err
	}
	return run, nil
}

func appendRunEvent(ctx context.Context, tx *sql.Tx, run ProjectRun, kind string, data any) error {
	if run.State == "completed" || run.State == "cancelled" || run.State == "failed" {
		if _, err := tx.ExecContext(ctx, `UPDATE public.agent_sessions SET state=CASE WHEN $3='completed' THEN 'completed' ELSE 'interrupted' END,ended_at=clock_timestamp() WHERE project_id=$1 AND run_id=$2 AND path='main' AND state='active'`, run.ProjectID, run.ID, run.State); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		WITH event AS (
			INSERT INTO public.run_events(project_id,run_id,seq,revision,kind,payload)
			VALUES ($1,$2,$3,$4,$5,$6) RETURNING id
		)
		INSERT INTO public.outbox(event_id) SELECT id FROM event
	`, run.ProjectID, run.ID, run.LastSeq, run.Revision, kind, raw)
	return err
}
