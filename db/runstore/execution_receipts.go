package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

type ExecutionReceipt struct {
	ID       int64      `json:"id"`
	Attempt  int64      `json:"attempt_id"`
	Revision int64      `json:"revision"`
	Tool     string     `json:"tool"`
	State    string     `json:"state"`
	Started  time.Time  `json:"started_at"`
	Finished *time.Time `json:"finished_at,omitempty"`
	toolreceipt.Result
}

func (es *ExplorationStore) BeginReceipt(ctx context.Context, intent int64, tool string) (int64, error) {
	var id int64
	err := es.store.pool.QueryRowContext(ctx, `INSERT INTO public.execution_receipts(exploration_id,revision,attempt_id,tool)
 SELECT exploration_id,revision,id,$5 FROM public.exploration_attempts WHERE exploration_id=$1 AND intent_id=$2
 AND id=$3 AND revision=$4 AND state='running' FOR SHARE RETURNING id`, es.expID, intent, ExecutionAttempt(ctx), ExecutionRevision(ctx), tool).Scan(&id)
	return id, err
}
func (es *ExplorationStore) FinishReceipt(ctx context.Context, id int64, state string, r toolreceipt.Result) error {
	if state != "ok" && state != "failed" && state != "unknown" {
		return errors.New("invalid result")
	}
	res, err := es.store.pool.ExecContext(ctx, `UPDATE public.execution_receipts SET state=$3,target=$4,digest=$5,size_bytes=$6,exit_code=$7,http_status=$8,finished_at=clock_timestamp()
 WHERE exploration_id=$1 AND id=$2 AND attempt_id=$9 AND state='pending'`, es.expID, id, state, utf8Clean(r.Target), r.Digest, r.Size, r.ExitCode, r.HTTPStatus, ExecutionAttempt(ctx))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrAegissStale
	}
	return nil
}

const receiptCols = `id,attempt_id,revision,tool,state,started_at,finished_at,target,digest,size_bytes,exit_code,http_status`

func scanReceipt(row aegissScanner) (ExecutionReceipt, error) {
	var r ExecutionReceipt
	err := row.Scan(&r.ID, &r.Attempt, &r.Revision, &r.Tool, &r.State, &r.Started, &r.Finished, &r.Target, &r.Digest, &r.Size, &r.ExitCode, &r.HTTPStatus)
	return r, err
}
func (es *ExplorationStore) Receipts(ctx context.Context, before int64) ([]ExecutionReceipt, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT `+receiptCols+` FROM public.execution_receipts WHERE exploration_id=$1 AND ($2::bigint=0 OR id<$2) ORDER BY id DESC LIMIT 100`, es.expID, before)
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
		r, err := scanReceipt(es.store.pool.QueryRowContext(ctx, `SELECT `+receiptCols+` FROM public.execution_receipts WHERE id=$1 AND exploration_id=$2 AND attempt_id=$3 AND state='ok'`, id, es.expID, ExecutionAttempt(ctx)))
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
