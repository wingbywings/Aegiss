package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/wingbywings/Aegiss/internal/toolguard"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

// ClassifiedUncertainReceipt is an unconfirmed write or command plus whether
// Planner can inspect the workspace instead of pausing for an operator.
type ClassifiedUncertainReceipt struct {
	UncertainReceipt
	Command     string `json:"command,omitempty"`
	Inspectable bool   `json:"inspectable"`
}

type receiptQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (es *ExplorationStore) ClassifiedUncertainReceipts(ctx context.Context) ([]ClassifiedUncertainReceipt, error) {
	return es.classifiedUncertainReceipts(ctx, es.store.pool, 0, false)
}

func (es *ExplorationStore) classifiedUncertainReceipts(ctx context.Context, q receiptQuerier, attemptID int64, runningOnly bool) ([]ClassifiedUncertainReceipt, error) {
	query := `
		SELECT r.id, r.attempt_id, r.revision, r.tool, r.state, r.started_at, r.finished_at,
			r.target, r.digest, r.size_bytes, r.exit_code, r.http_status, a.intent_id, a.owner
		FROM public.execution_receipts r
		JOIN public.exploration_attempts a ON a.id = r.attempt_id
		JOIN public.explorations e ON e.id = r.exploration_id
		WHERE r.exploration_id=$1 AND r.revision=e.revision
			AND r.state IN ('pending','unknown')
			AND r.tool NOT IN ('Read','WebFetch','domain_library')`
	args := []any{es.expID}
	if attemptID > 0 {
		query += ` AND r.attempt_id=$2`
		args = append(args, attemptID)
	}
	if runningOnly {
		query += ` AND a.state='running'`
	}
	query += ` ORDER BY r.id`
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var items []ClassifiedUncertainReceipt
	for rows.Next() {
		var item ClassifiedUncertainReceipt
		if err := rows.Scan(&item.ID, &item.Attempt, &item.Revision, &item.Tool, &item.State, &item.Started, &item.Finished,
			&item.Target, &item.Digest, &item.Size, &item.ExitCode, &item.HTTPStatus, &item.IntentID, &item.Owner); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	usesByAttempt := map[int64][]Activity{}
	for i := range items {
		uses, ok := usesByAttempt[items[i].Attempt]
		if !ok {
			uses, err = attemptToolUses(ctx, q, es.expID, items[i].Attempt)
			if err != nil {
				return nil, err
			}
			usesByAttempt[items[i].Attempt] = uses
		}
		items[i].Command = matchReceiptCommand(uses, items[i].UncertainReceipt)
		items[i].Inspectable = toolguard.InspectableInterruptedTool(items[i].Tool, items[i].Command)
	}
	return items, nil
}

func (es *ExplorationStore) attemptHasUnsafeUncertain(ctx context.Context, q receiptQuerier, attemptID int64) (bool, error) {
	items, err := es.classifiedUncertainReceipts(ctx, q, attemptID, false)
	if err != nil {
		return false, err
	}
	for _, item := range items {
		if !item.Inspectable {
			return true, nil
		}
	}
	return false, nil
}

func (es *ExplorationStore) runningHasUnsafeUncertain(ctx context.Context, q receiptQuerier) (bool, error) {
	items, err := es.classifiedUncertainReceipts(ctx, q, 0, true)
	if err != nil {
		return false, err
	}
	for _, item := range items {
		if !item.Inspectable {
			return true, nil
		}
	}
	return false, nil
}

func attemptToolUses(ctx context.Context, q receiptQuerier, expID, attemptID int64) ([]Activity, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, exploration_id, intent_id, attempt_id, worker, kind, tool, tool_use_id, is_error,
			summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, created_at
		FROM public.task_activities
		WHERE exploration_id=$1 AND attempt_id=$2 AND kind='tool_use'
		ORDER BY id`, expID, attemptID)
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

func matchReceiptCommand(uses []Activity, receipt UncertainReceipt) string {
	if receipt.Target != "" {
		for _, use := range uses {
			if use.Tool != receipt.Tool {
				continue
			}
			command := activityCommand(use)
			if command != "" && toolreceipt.Hash([]byte(command)) == receipt.Target {
				return command
			}
		}
	}
	var best string
	var bestDelta time.Duration = -1
	for _, use := range uses {
		if use.Tool != receipt.Tool {
			continue
		}
		delta := use.CreatedAt.Sub(receipt.Started)
		if delta < 0 {
			delta = -delta
		}
		if bestDelta < 0 || delta < bestDelta {
			bestDelta = delta
			best = activityCommand(use)
		}
	}
	return best
}

func activityCommand(use Activity) string {
	detail := strings.TrimSpace(use.Detail)
	if detail == "" {
		return strings.TrimSpace(use.Summary)
	}
	var payload map[string]any
	if json.Unmarshal([]byte(detail), &payload) == nil {
		for _, key := range []string{"command", "path", "file_path", "target"} {
			if value, ok := payload[key].(string); ok && strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		}
	}
	return detail
}
