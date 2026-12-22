package runstore

import (
	"context"
	"database/sql"
	"errors"
)

// Called while holding the exploration lock, before clearing running attempts.
func (es *ExplorationStore) queueInterrupts(ctx context.Context, tx *sql.Tx, attempt int64) (bool, error) {
	items, err := es.classifiedUncertainReceipts(ctx, tx, attempt, attempt == 0)
	if err != nil {
		return false, err
	}
	unsafe := false
	for _, r := range items {
		kind := "inspect"
		if !r.Inspectable {
			unsafe = true
			kind = "pause"
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.exploration_interrupts(exploration_id,revision,kind,event_id,attempt_id)
  VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, es.expID, r.Revision, kind, r.ID, r.Attempt); err != nil {
			return false, err
		}
	}
	return unsafe, nil
}

// Claim the pending events and append one durable activity in the same
// transaction. A second publisher or crash recovery cannot append it again.
func (es *ExplorationStore) AppendInterruptNotice(ctx context.Context, revision, attempt int64, inspect bool, render func([]ClassifiedUncertainReceipt, []int64) Activity) (*Activity, error) {
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	status := "open"
	kinds := []string{"inspect"}
	if !inspect {
		status = "paused"
		kinds = []string{"pause", "approval"}
	}
	var ok bool
	err = tx.QueryRowContext(ctx, `SELECT true FROM public.explorations WHERE id=$1 AND revision=$2 AND status=$3
 AND ($3='open' OR summary=$4) FOR UPDATE`, es.expID, revision, status, UnconfirmedOperationSummary).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT kind,event_id,attempt_id FROM public.exploration_interrupts
 WHERE exploration_id=$1 AND revision=$2 AND kind=ANY($3) AND activity_id IS NULL AND resolved_at IS NULL
 AND ($4::bigint=0 OR attempt_id=$4) ORDER BY event_id`, es.expID, revision, kinds, attempt)
	if err != nil {
		return nil, err
	}
	var approvals, attempts []int64
	wanted := map[int64]bool{}
	for rows.Next() {
		var kind string
		var id, aid int64
		if err = rows.Scan(&kind, &id, &aid); err != nil {
			rows.Close()
			return nil, err
		}
		if kind == "approval" {
			approvals = append(approvals, id)
		} else {
			wanted[id] = true
			attempts = append(attempts, aid)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(wanted)+len(approvals) == 0 {
		return nil, nil
	}
	var receipts []ClassifiedUncertainReceipt
	if len(wanted) > 0 {
		items, err := es.classifiedUncertainReceipts(ctx, tx, 0, false, attempts...)
		if err != nil {
			return nil, err
		}
		for _, r := range items {
			if wanted[r.ID] && r.State == "unknown" {
				receipts = append(receipts, r)
			}
		}
		if len(receipts) != len(wanted) {
			return nil, ErrAegissStale
		}
	}
	a := render(receipts, approvals)
	a.ExplorationID = es.expID
	if err = appendActivity(ctx, tx, &a); err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.exploration_interrupts SET activity_id=$5
 WHERE exploration_id=$1 AND revision=$2 AND kind=ANY($3) AND activity_id IS NULL AND resolved_at IS NULL
 AND ($4::bigint=0 OR attempt_id=$4)`, es.expID, revision, kinds, attempt, a.ID)
	if err != nil {
		return nil, err
	}
	return &a, tx.Commit()
}

func (s *AegissStore) PendingInterruptTasks(ctx context.Context) ([]int64, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT DISTINCT i.exploration_id FROM public.exploration_interrupts i
 JOIN public.explorations e ON e.id=i.exploration_id AND e.revision=i.revision
 WHERE i.activity_id IS NULL AND i.resolved_at IS NULL AND e.status IN ('paused','open')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
