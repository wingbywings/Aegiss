package runstore

import (
	"context"
	"encoding/json"
	"time"
)

type ExternalDecision struct {
	Disposition string    `json:"disposition"`
	EvidenceID  int64     `json:"input_version,string"`
	EvidenceSHA string    `json:"input_sha256"`
	DecidedAt   time.Time `json:"decided_at"`
}

func ValidExternalDisposition(value string) bool {
	switch value {
	case "applied", "not_applied", "compensated":
		return true
	}
	return false
}

type ExternalReconciliation struct {
	AttemptID  int64             `json:"attempt_id,string"`
	Generation int64             `json:"generation"`
	Step       string            `json:"step"`
	Decision   *ExternalDecision `json:"decision,omitempty"`
}

const externalReconciliationFields = "id,generation,step_key,receipt->'manual_reconciliation'"

func scanExternalReconciliation(row aegissScanner) (ExternalReconciliation, error) {
	var item ExternalReconciliation
	var decision []byte
	err := row.Scan(&item.AttemptID, &item.Generation, &item.Step, &decision)
	if err != nil || len(decision) == 0 {
		return item, err
	}
	return item, json.Unmarshal(decision, &item.Decision)
}

func (s *AegissStore) ListExternalReconciliation(ctx context.Context, project, run, after int64, limit int) ([]ExternalReconciliation, error) {
	if _, err := s.GetProjectRun(ctx, project, run); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+externalReconciliationFields+`
		FROM public.run_attempts WHERE project_id=$1 AND run_id=$2 AND id>$3 AND effect='external' AND state='unknown'
		ORDER BY id LIMIT $4`, project, run, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ExternalReconciliation{}
	for rows.Next() {
		item, err := scanExternalReconciliation(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// ReconcileExternalAttempt records an owner's finding and its immutable
// evidence. Even a confirmed outcome never schedules another external action.
func (s *AegissStore) ReconcileExternalAttempt(ctx context.Context, project, run, attempt, revision int64,
	disposition string, evidence int64) (ExternalReconciliation, error) {
	if !ValidExternalDisposition(disposition) {
		return ExternalReconciliation{}, ErrAegissConflict
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ExternalReconciliation{}, err
	}
	defer tx.Rollback()
	current, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+`
		FROM public.runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, run))
	if err != nil {
		return ExternalReconciliation{}, err
	}
	item, err := scanExternalReconciliation(tx.QueryRowContext(ctx, `SELECT `+externalReconciliationFields+`
		FROM public.run_attempts WHERE project_id=$1 AND run_id=$2 AND id=$3 AND effect='external' AND state='unknown'
		FOR UPDATE`, project, run, attempt))
	if err != nil {
		return item, err
	}
	if item.Decision != nil {
		if item.Decision.Disposition == disposition && item.Decision.EvidenceID == evidence {
			return item, nil
		}
		return item, ErrAegissConflict
	}
	if current.Revision != revision {
		return item, ErrAegissStale
	}
	if current.State != "blocked" {
		return item, ErrAegissConflict
	}
	decision := ExternalDecision{Disposition: disposition, EvidenceID: evidence}
	if err := tx.QueryRowContext(ctx, `SELECT sha256,clock_timestamp() FROM public.uploads WHERE project_id=$1 AND id=$2`,
		project, evidence).Scan(&decision.EvidenceSHA, &decision.DecidedAt); err != nil {
		return item, err
	}
	raw, err := json.Marshal(decision)
	if err != nil {
		return item, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.run_attempts SET receipt=coalesce(receipt,'{}'::jsonb) || jsonb_build_object('manual_reconciliation',$4::jsonb)
		WHERE project_id=$1 AND run_id=$2 AND id=$3`, project, run, attempt, raw); err != nil {
		return item, err
	}
	item.Decision = &decision
	if _, err := transitionRun(ctx, tx, current, current.State, "step.reconciled", item); err != nil {
		return item, err
	}
	return item, tx.Commit()
}
