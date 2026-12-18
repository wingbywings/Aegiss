package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type ModelPricing struct {
	Priced bool  `json:"priced"`
	Input  int64 `json:"input_micros"`
	Output int64 `json:"output_micros"`
}

type ModelCall struct {
	ID      int64           `json:"id,string"`
	Model   string          `json:"model"`
	State   string          `json:"state"`
	Used    *int64          `json:"used_micros,omitempty"`
	Pricing ModelPricing    `json:"pricing"`
	Usage   json.RawMessage `json:"usage,omitempty"`
	Reply   *string         `json:"-"`
	Reason  string          `json:"reason,omitempty"`
	Expires time.Time       `json:"expires_at"`
}

const modelCallFields = "id,model,state,used_micros,pricing,usage,response,reason,expires_at"

func scanModelCall(row aegissScanner) (ModelCall, error) {
	var call ModelCall
	var price, usage []byte
	err := row.Scan(&call.ID, &call.Model, &call.State, &call.Used, &price, &usage, &call.Reply, &call.Reason, &call.Expires)
	if err == nil {
		err = json.Unmarshal(price, &call.Pricing)
		call.Usage = usage
	}
	return call, err
}

func (s *AegissStore) BeginModelCall(ctx context.Context, claim RunPlanning, session AgentSession, key, model string, price ModelPricing,
	timeout time.Duration) (ModelCall, bool, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ModelCall{}, false, err
	}
	defer tx.Rollback()
	phase := "planning"
	if claim.Run.State == "evaluating" && session.Path == "planner/proof" && session.ID == claim.Session.ID {
		phase = "evaluating"
	}
	if err := lockRunLease(ctx, tx, claim.Run, phase); err != nil {
		return ModelCall{}, false, err
	}
	run := claim.Run
	call, err := scanModelCall(tx.QueryRowContext(ctx, `SELECT `+modelCallFields+` FROM public.model_calls
		WHERE project_id=$1 AND run_id=$2 AND call_key=$3 FOR UPDATE`, run.ProjectID, run.ID, key))
	if err == nil {
		if call.State == "reserved" {
			if _, err := tx.ExecContext(ctx, `UPDATE public.model_calls SET state='unknown',reason='claim_superseded'
				WHERE project_id=$1 AND id=$2 AND session_id<>$3 AND state='reserved' AND expires_at<=clock_timestamp()`,
				run.ProjectID, call.ID, session.ID); err != nil {
				return ModelCall{}, false, err
			}
			return call, false, tx.Commit()
		}
		return call, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return call, false, err
	}
	pricing, err := json.Marshal(price)
	if err != nil {
		return call, false, err
	}
	// Bound the lifetime of an in-flight call for crash recovery.
	lease := max(45*time.Second, timeout+20*time.Second)
	call, err = scanModelCall(tx.QueryRowContext(ctx, `INSERT INTO public.model_calls(project_id,run_id,session_id,call_key,model,state,reserved_micros,pricing,expires_at)
		VALUES($1,$2,$3,$4,$5,'reserved',$6,$7,clock_timestamp()+$8*interval '1 millisecond') RETURNING `+modelCallFields,
		run.ProjectID, run.ID, session.ID, key, model, 0, pricing, lease.Milliseconds()))
	if err != nil {
		return call, false, err
	}
	if err := insertAgentTrace(ctx, tx, run, session.ID, "model.reserved", model); err != nil {
		return call, false, err
	}
	return call, true, tx.Commit()
}

func (s *AegissStore) FinishModelCall(ctx context.Context, project, id int64, used *int64, usage json.RawMessage, reply *string, reason string) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	call, err := scanModelCall(tx.QueryRowContext(ctx, `SELECT `+modelCallFields+` FROM public.model_calls WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id))
	if err != nil {
		return err
	}
	if call.State != "reserved" {
		if call.Reason == reason && samePointer(call.Used, used) && samePointer(call.Reply, reply) {
			return nil
		}
		return ErrAegissStale
	}
	state := "unknown"
	if reply != nil {
		state = "settled"
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.model_calls SET state=$3,used_micros=$4,usage=$5,response=$6,reason=$7
		WHERE project_id=$1 AND id=$2`, project, id, state, used, usage, reply, reason)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.agent_trace(project_id,run_id,session_id,kind,reference)
		SELECT project_id,run_id,session_id,$3,model FROM public.model_calls WHERE project_id=$1 AND id=$2`,
		project, id, "model."+state)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func samePointer[T comparable](a, b *T) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func (s *AegissStore) ListModelCalls(ctx context.Context, project, run int64) ([]ModelCall, error) {
	if _, err := s.GetProjectRun(ctx, project, run); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+modelCallFields+` FROM public.model_calls WHERE project_id=$1 AND run_id=$2 ORDER BY id LIMIT 100`, project, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ModelCall{}
	for rows.Next() {
		item, err := scanModelCall(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

type RunWait struct {
	NeedsInput bool   `json:"needs_input,omitempty"`
	Kind       string `json:"kind"`
	Reason     string `json:"reason"`
}

func (s *AegissStore) ParkPlanning(ctx context.Context, claim RunPlanning, wait RunWait) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockPlanningClaim(ctx, tx, claim); err != nil {
		return err
	}
	run := claim.Run
	if len(claim.WorkerDrafts) > 0 && wait.Kind == "stalled" && !wait.NeedsInput {
		if _, err = tx.ExecContext(ctx, `UPDATE public.agent_sessions SET snapshot=jsonb_set(snapshot,'{worker_drafts}',$5::jsonb)
 WHERE project_id=$1 AND run_id=$2 AND id=$3 AND claim_revision=$4 AND path='planner' AND state='active'`,
			run.ProjectID, run.ID, claim.Session.ID, run.Revision, claim.WorkerDrafts); err != nil {
			return err
		}
	}
	if err := finishPlanningSessions(ctx, tx, claim, false); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.run_waits(project_id,run_id,kind,reason)
		VALUES($1,$2,$3,$4)
		ON CONFLICT(project_id,run_id) DO UPDATE SET kind=excluded.kind,reason=excluded.reason,created_at=clock_timestamp()`,
		run.ProjectID, run.ID, wait.Kind, wait.Reason)
	if err != nil {
		return err
	}
	if _, err := transitionRun(ctx, tx, run, "waiting", "run.waiting", wait); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) GetRunWait(ctx context.Context, project, run int64) (*RunWait, error) {
	return readRunWait(ctx, s.pool, project, run)
}

// Only an explicit request_input is answerable. For older events the last
// recorded decision must match this exact interruption and question.
func readRunWait(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, project, run int64) (*RunWait, error) {
	var w RunWait
	var legacy string
	err := q.QueryRowContext(ctx, `SELECT w.kind,w.reason,
 coalesce(e.payload->>'needs_input','')='true',
 CASE WHEN w.kind='stalled' AND NOT (e.payload ? 'needs_input') THEN coalesce((
 SELECT m.response FROM public.model_calls m JOIN public.agent_sessions s
 ON (m.project_id,m.run_id,m.session_id)=(s.project_id,s.run_id,s.id)
 WHERE s.project_id=w.project_id AND s.run_id=w.run_id AND s.claim_revision=e.revision-1 AND s.path='planner'
 ORDER BY m.id DESC LIMIT 1),'') ELSE '' END
 FROM public.run_waits w JOIN public.runs r ON (r.project_id,r.id)=(w.project_id,w.run_id)
 LEFT JOIN public.run_events e ON (e.project_id,e.run_id,e.revision)=(r.project_id,r.id,r.revision) AND e.kind='run.waiting'
 WHERE w.project_id=$1 AND w.run_id=$2`, project, run).Scan(&w.Kind, &w.Reason, &w.NeedsInput, &legacy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if legacy != "" {
		var d map[string]string
		w.NeedsInput = json.Unmarshal([]byte(legacy), &d) == nil && len(d) == 1 && d["wait"] != "" && d["wait"] == w.Reason
	}
	w.NeedsInput = w.NeedsInput && w.Kind == "stalled"
	return &w, nil
}

func (s *AegissStore) RunOwnerHints(ctx context.Context, project, run int64, session AgentSession) ([]string, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT body FROM (
		SELECT m.body,m.created_at FROM public.agent_messages m JOIN public.agent_sessions recipient
			ON (recipient.project_id,recipient.run_id,recipient.id)=(m.project_id,m.run_id,m.recipient_id)
		WHERE m.project_id=$1 AND m.run_id=$2 AND m.sender_id IS NULL AND (CASE WHEN $4::bigint>0 THEN recipient.id=$4 ELSE recipient.path=$3 OR (recipient.path='main' AND $3='planner') END) AND m.expires_at>clock_timestamp()
		UNION ALL SELECT body,created_at FROM public.takeover_inputs WHERE project_id=$1 AND run_id=$2 AND $3='planner'
		UNION ALL SELECT note,created_at FROM public.evaluation_reviews WHERE project_id=$1 AND run_id=$2 AND $3='planner' AND decision='rework'
 ) hints ORDER BY created_at DESC LIMIT 8`, project, run, session.Path, workerRecipient(session))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hints []string
	for rows.Next() {
		var hint string
		if err := rows.Scan(&hint); err != nil {
			return nil, err
		}
		hints = append(hints, hint)
	}
	return hints, rows.Err()
}

// Keys are local to a planning round. Reusing a key must not transfer a
// previous worker's private guidance to a new goal.
func workerRecipient(session AgentSession) int64 {
	if session.Role.Kind == "worker" {
		return session.ID
	}
	return 0
}
