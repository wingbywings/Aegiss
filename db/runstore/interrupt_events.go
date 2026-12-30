package runstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/wingbywings/Aegiss/internal/toolguard"
)

// Called while holding the exploration lock, before clearing running attempts.
func (es *ExplorationStore) queueInterrupts(ctx context.Context, tx *sql.Tx, attempt int64, cause string) (bool, error) {
	// BeginReceipt takes FOR SHARE on the attempt. Fence new calls first,
	// then race FinishReceipt on the pending row itself. Classify only after
	// the winning terminal state is visible, including during startup recovery.
	if _, err := tx.ExecContext(ctx, `SELECT id FROM public.exploration_attempts
   WHERE exploration_id=$1 AND state='running' AND ($2::bigint=0 OR id=$2)
   ORDER BY id FOR UPDATE`, es.expID, attempt); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.execution_receipts r
   SET state='unknown',finished_at=clock_timestamp()
   FROM public.explorations e WHERE e.id=$1 AND r.exploration_id=e.id AND r.revision=e.revision
   AND ($2::bigint=0 OR r.attempt_id=$2) AND r.state='pending'`, es.expID, attempt); err != nil {
		return false, err
	}
	items, err := es.classifiedUncertainReceipts(ctx, tx, attempt, attempt == 0)
	if err != nil {
		return false, err
	}
	allowTimeoutRecover := cause == "worker_timeout" && !toolguard.StrictTimeoutPause()
	unsafe := false
	for _, r := range items {
		kind := "inspect"
		if !r.Inspectable && !(allowTimeoutRecover && r.TimeoutRecoverable) {
			unsafe = true
			kind = "pause"
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.exploration_interrupts(exploration_id,revision,kind,event_id,attempt_id,queued_at)
  VALUES($1,$2,$3,$4,$5,clock_timestamp()) ON CONFLICT DO NOTHING`, es.expID, r.Revision, kind, r.ID, r.Attempt); err != nil {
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
	// A pause has one durable activity for all workers until resume. Read-only
	// notices remain per-attempt. A new pause in the same revision gets a new ID.
	if !inspect {
		attempt = 0
	}
	rows, err := tx.QueryContext(ctx, `SELECT kind,event_id,attempt_id,activity_id FROM public.exploration_interrupts
 WHERE exploration_id=$1 AND revision=$2 AND kind=ANY($3) AND resumed_at IS NULL
 AND ($4::bigint=0 OR attempt_id=$4) AND (NOT $5 OR (activity_id IS NULL AND resolved_at IS NULL))
 ORDER BY queued_at NULLS FIRST,event_id`, es.expID, revision, kinds, attempt, inspect)
	if err != nil {
		return nil, err
	}
	var approvals, attempts, order []int64
	var activityID int64
	var pending bool

	for rows.Next() {
		var kind string
		var id, aid int64
		var published sql.NullInt64
		if err = rows.Scan(&kind, &id, &aid, &published); err != nil {
			rows.Close()
			return nil, err
		}
		if !published.Valid {
			pending = true
		} else if activityID == 0 {
			activityID = published.Int64
		}
		if kind == "approval" {
			approvals = append(approvals, id)
		} else {
			order = append(order, id)
			attempts = append(attempts, aid)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if !pending {
		return nil, nil
	}
	var receipts []ClassifiedUncertainReceipt
	if len(order) > 0 {
		items, err := es.classifiedUncertainReceipts(ctx, tx, 0, false, attempts...)
		if err != nil {
			return nil, err
		}
		byID := make(map[int64]ClassifiedUncertainReceipt, len(items))
		for _, r := range items {
			byID[r.ID] = r
		}
		for _, id := range order {
			r := byID[id]
			if r.State != "unknown" {
				return nil, ErrAegissStale
			}
			receipts = append(receipts, r)
		}
	}
	a := render(receipts, approvals)
	a.ExplorationID = es.expID
	if !inspect {
		a.NoticeVersion = len(order) + len(approvals)
	}
	if activityID == 0 {
		err = appendActivity(ctx, tx, &a)
	} else {
		err = tx.QueryRowContext(ctx, `UPDATE public.task_activities SET summary=$3,detail=$4,notice_version=$7
 WHERE exploration_id=$1 AND id=$2 AND tool=$5 AND kind=$6 RETURNING id,created_at`,
			es.expID, activityID, utf8Clean(a.Summary), utf8Clean(a.Detail), a.Tool, a.Kind, a.NoticeVersion).Scan(&a.ID, &a.CreatedAt)
	}
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.exploration_interrupts SET activity_id=$5
 WHERE exploration_id=$1 AND revision=$2 AND kind=ANY($3) AND activity_id IS NULL AND resumed_at IS NULL AND resolved_at IS NULL
 AND ($4::bigint=0 OR attempt_id=$4)`, es.expID, revision, kinds, attempt, a.ID)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	if !inspect {
		es.notifyPause()
	}
	return &a, nil
}

func (s *AegissStore) PendingInterruptTasks(ctx context.Context) ([]int64, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT DISTINCT i.exploration_id FROM public.exploration_interrupts i
 JOIN public.explorations e ON e.id=i.exploration_id AND e.revision=i.revision
 WHERE i.activity_id IS NULL AND i.resumed_at IS NULL AND i.resolved_at IS NULL AND e.status IN ('paused','open')`)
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

// All paths reopening a task close the incident, independently of any review.
func recordInterruptResume(ctx context.Context, tx *sql.Tx, id, revision int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE public.exploration_pauses SET resumed_at=statement_timestamp() WHERE exploration_id=$1 AND revision=$2 AND resumed_at IS NULL`, id, revision); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE public.exploration_interrupts SET resumed_at=statement_timestamp()
 WHERE exploration_id=$1 AND revision=$2 AND kind IN ('pause','approval') AND resumed_at IS NULL`, id, revision)
	return err
}

// ReviewInterrupt records an operator's one-time assessment. It does not
// certify a receipt, approve a request, or change a task's dispatch state.
func (es *ExplorationStore) ReviewInterrupt(ctx context.Context, revision, receipt int64, applied bool) error {
	resolution := "operator_observed_no_effect"
	if applied {
		resolution = "operator_observed_effect"
	}
	res, err := es.store.pool.ExecContext(ctx, `UPDATE public.exploration_interrupts i
 SET resolution=$4,resolved_at=clock_timestamp()
 FROM public.execution_receipts r WHERE i.exploration_id=$1 AND i.revision=$2 AND i.event_id=$3
 AND i.kind='pause' AND (i.activity_id IS NOT NULL OR i.resumed_at IS NOT NULL) AND i.resolved_at IS NULL
 AND r.id=i.event_id AND r.exploration_id=i.exploration_id AND r.revision=i.revision
 AND r.attempt_id=i.attempt_id AND r.state='unknown'`, es.expID, revision, receipt, resolution)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrAegissStale
	}
	es.notifyPause()
	return nil
}
