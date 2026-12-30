package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

// ReceiptObservation records the tool's return before cancellation handling.
// It is not proof of success, even when the provisional result was "ok".
type ReceiptObservation struct {
	ReturnedAt   time.Time `json:"returned_at"`
	Provisional  string    `json:"provisional_state"`
	Cancellation string    `json:"cancellation,omitempty"`
	ExitCode     *int      `json:"exit_code,omitempty"`
	HTTPStatus   *int      `json:"http_status,omitempty"`
	Digest       string    `json:"sha256,omitempty"`
	Size         int64     `json:"size_bytes"`
}

type ExecutionReceipt struct {
	Interrupt   json.RawMessage `json:"interrupt,omitempty"`
	Observation json.RawMessage `json:"observation,omitempty"`
	ID          int64           `json:"id"`
	Attempt     int64           `json:"attempt_id"`
	Revision    int64           `json:"revision"`
	Tool        string          `json:"tool"`
	State       string          `json:"state"`
	Started     time.Time       `json:"started_at"`
	Finished    *time.Time      `json:"finished_at,omitempty"`
	toolreceipt.Result
}

func (es *ExplorationStore) BeginReceipt(ctx context.Context, intent int64, tool string) (int64, error) {
	return es.beginReceipt(ctx, intent, tool, "")
}

func (es *ExplorationStore) BeginBashReceipt(ctx context.Context, intent int64, command string) (int64, error) {
	return es.beginReceipt(ctx, intent, "Bash", toolreceipt.Hash([]byte(command)))
}

func (es *ExplorationStore) beginReceipt(ctx context.Context, intent int64, tool, target string) (int64, error) {
	var id int64
	err := es.store.pool.QueryRowContext(ctx, `INSERT INTO public.execution_receipts(exploration_id,revision,attempt_id,tool,target)
 SELECT exploration_id,revision,id,$5,$6 FROM public.exploration_attempts WHERE exploration_id=$1 AND intent_id=$2
 AND id=$3 AND revision=$4 AND state='running' FOR SHARE RETURNING id`, es.expID, intent, ExecutionAttempt(ctx), ExecutionRevision(ctx), tool, target).Scan(&id)
	return id, err
}
func (es *ExplorationStore) FinishReceipt(ctx context.Context, id int64, state string, r toolreceipt.Result) error {
	return es.FinishObservedReceipt(ctx, id, state, r, nil)
}

// FinishObservedReceipt never changes a terminal state. A return racing with
// settlement may attach its observation once, but still gets ErrAegissStale.
func (es *ExplorationStore) FinishObservedReceipt(ctx context.Context, id int64, state string, r toolreceipt.Result, obs *ReceiptObservation) error {
	if state != "ok" && state != "failed" && state != "unknown" {
		return errors.New("invalid result")
	}
	var audit []byte
	if obs != nil {
		snapshot := *obs
		snapshot.Digest, snapshot.Size, snapshot.ExitCode, snapshot.HTTPStatus = r.Digest, r.Size, r.ExitCode, r.HTTPStatus
		var err error
		audit, err = json.Marshal(snapshot)
		if err != nil {
			return err
		}
	}
	res, err := es.store.pool.ExecContext(ctx, `UPDATE public.execution_receipts SET state=$3,observation=$11,target=CASE WHEN $3='unknown' AND $4='' THEN target ELSE $4 END,request_target=$5,digest=$6,size_bytes=$7,exit_code=$8,http_status=$9,finished_at=clock_timestamp()
 WHERE exploration_id=$1 AND id=$2 AND attempt_id=$10 AND state='pending'`, es.expID, id, state, utf8Clean(r.Target), utf8Clean(r.RequestTarget), r.Digest, r.Size, r.ExitCode, r.HTTPStatus, ExecutionAttempt(ctx), audit)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		if obs != nil {
			late, writeErr := es.store.pool.ExecContext(ctx, `UPDATE public.execution_receipts SET observation=$4
    WHERE exploration_id=$1 AND id=$2 AND attempt_id=$3 AND state='unknown' AND observation IS NULL`, es.expID, id, ExecutionAttempt(ctx), audit)
			if writeErr != nil {
				return writeErr
			}
			if changed, _ := late.RowsAffected(); changed == 1 {
				es.notifyPause()
			}
		}
		return ErrAegissStale
	}
	return nil
}

const receiptCols = `id,attempt_id,revision,tool,state,started_at,finished_at,target,request_target,digest,size_bytes,exit_code,http_status`

const auditReceiptCols = receiptCols + `,observation,
 (SELECT jsonb_build_object('activity_id',i.activity_id,'kind',i.kind,'queued_at',i.queued_at,
    'cause',a.interrupt_cause,'resumed_at',i.resumed_at,'resolution',nullif(i.resolution,''),'resolved_at',i.resolved_at)
 FROM public.exploration_interrupts i JOIN public.exploration_attempts a ON a.id=i.attempt_id
 WHERE i.exploration_id=execution_receipts.exploration_id AND i.revision=execution_receipts.revision
 AND i.event_id=execution_receipts.id AND i.kind IN ('pause','inspect') AND i.attempt_id=execution_receipts.attempt_id)`

func scanReceipt(row aegissScanner) (ExecutionReceipt, error) {
	var r ExecutionReceipt
	var observation, interrupt []byte
	err := row.Scan(&r.ID, &r.Attempt, &r.Revision, &r.Tool, &r.State, &r.Started, &r.Finished, &r.Target, &r.RequestTarget, &r.Digest, &r.Size, &r.ExitCode, &r.HTTPStatus, &observation, &interrupt)
	r.Observation, r.Interrupt = observation, interrupt
	return r, err
}

// UncertainReceipt is a write or command whose result was not observed.
// Read, WebFetch and domain_library are omitted because they can be retried.
type UncertainReceipt struct {
	ExecutionReceipt
	IntentID int64  `json:"intent_id"`
	Owner    string `json:"owner"`
}

func (es *ExplorationStore) UncertainReceipts(ctx context.Context) ([]UncertainReceipt, error) {
	rows, err := es.store.pool.QueryContext(ctx, `
		SELECT r.id, r.attempt_id, r.revision, r.tool, r.state, r.started_at, r.finished_at,
			r.target, r.digest, r.size_bytes, r.exit_code, r.http_status, a.intent_id, a.owner
		FROM public.execution_receipts r
		JOIN public.exploration_attempts a ON a.id = r.attempt_id
		JOIN public.explorations e ON e.id = r.exploration_id
		WHERE r.exploration_id=$1 AND r.revision=e.revision
			AND r.state IN ('pending','unknown')
			AND r.tool NOT IN ('Read','WebFetch','domain_library')
		ORDER BY r.id`, es.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UncertainReceipt{}
	for rows.Next() {
		var item UncertainReceipt
		if err := rows.Scan(&item.ID, &item.Attempt, &item.Revision, &item.Tool, &item.State, &item.Started, &item.Finished,
			&item.Target, &item.Digest, &item.Size, &item.ExitCode, &item.HTTPStatus, &item.IntentID, &item.Owner); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (es *ExplorationStore) AttemptToolUses(ctx context.Context, attemptID int64) ([]Activity, error) {
	rows, err := es.store.pool.QueryContext(ctx, `
		SELECT id, exploration_id, intent_id, attempt_id, worker, kind, tool, tool_use_id, is_error,
			summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, created_at
		FROM public.task_activities
		WHERE exploration_id=$1 AND attempt_id=$2 AND kind='tool_use'
		ORDER BY id`, es.expID, attemptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		var a Activity
		if err := rows.Scan(&a.ID, &a.ExplorationID, &a.NodeID, &a.AttemptID, &a.Worker, &a.Kind, &a.Tool, &a.ToolUseID, &a.IsError,
			&a.Summary, &a.Detail, &a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (es *ExplorationStore) Receipts(ctx context.Context, before int64) ([]ExecutionReceipt, error) {
	return es.listReceipts(ctx, before, false)
}

func (es *ExplorationStore) PauseReceipts(ctx context.Context, before int64) ([]ExecutionReceipt, error) {
	return es.listReceipts(ctx, before, true)
}

func (es *ExplorationStore) listReceipts(ctx context.Context, before int64, pausesOnly bool) ([]ExecutionReceipt, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT `+auditReceiptCols+` FROM public.execution_receipts
 WHERE exploration_id=$1 AND ($2::bigint=0 OR id<$2) AND (NOT $3 OR EXISTS (
  SELECT FROM public.exploration_interrupts i WHERE i.exploration_id=$1 AND i.revision=execution_receipts.revision
  AND i.kind='pause' AND i.event_id=execution_receipts.id AND i.attempt_id=execution_receipts.attempt_id
 )) ORDER BY id DESC LIMIT 100`, es.expID, before, pausesOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ExecutionReceipt{}
	for rows.Next() {
		r, err := scanReceipt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Only server-sourced receipts can become part of a fact. Their terminal
// states cannot be updated, so a historical fact remains independently readable.
func (es *ExplorationStore) bindReceipts(ctx context.Context, p map[string]any) error {
	delete(p, "receipts")
	input, ok := p["receipt_ids"]
	if !ok {
		return nil
	}
	var ids []int64
	raw, err := json.Marshal(input)
	if err != nil || json.Unmarshal(raw, &ids) != nil || len(ids) == 0 || len(ids) > 32 {
		return errors.New("supply 1 to 32 receipt IDs")
	}
	receipts := make([]ExecutionReceipt, 0, len(ids))
	for _, id := range ids {
		r, err := scanReceipt(es.store.pool.QueryRowContext(ctx, `SELECT `+receiptCols+`,NULL::jsonb,NULL::jsonb FROM public.execution_receipts WHERE id=$1 AND exploration_id=$2 AND attempt_id=$3 AND state='ok'`, id, es.expID, ExecutionAttempt(ctx)))
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("receipt must be successful and from this attempt")
		}
		if err != nil {
			return err
		}
		receipts = append(receipts, r)
	}
	p["receipts"] = receipts
	return nil
}

func (es *ExplorationStore) Attempts(ctx context.Context, before int64) ([]json.RawMessage, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT to_jsonb(a) FROM public.exploration_attempts a WHERE exploration_id=$1 AND ($2::bigint=0 OR id<$2) ORDER BY id DESC LIMIT 100`, es.expID, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []json.RawMessage{}
	for rows.Next() {
		var item json.RawMessage
		if err := rows.Scan(&item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
