package runstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	WorkerHistoryHistorical = "historical"
	WorkerHistoryCurrent    = "current"
	WorkerHistoryAll        = "all"
	workerHistoryOutputMax  = 4000
)

var ErrInvalidWorkerHistoryScope = errors.New("invalid worker history scope")

type WorkerHistoryFilter struct {
	Before int64
	Query  string
	Limit  int
	Scope  string
}

type WorkerHistoryItem struct {
	IntentID      int64      `json:"intent_id"`
	Revision      int64      `json:"revision"`
	AttemptID     int64      `json:"attempt_id,omitempty"`
	Owner         string     `json:"owner,omitempty"`
	State         string     `json:"state"`
	Summary       string     `json:"summary,omitempty"`
	Detail        string     `json:"detail,omitempty"`
	BlockedReason string     `json:"blocked_reason,omitempty"`
	Output        string     `json:"output,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	Latest        string     `json:"latest,omitempty"`
	Steps         int        `json:"steps"`
	Current       bool       `json:"current"`
	StartedAt     *time.Time `json:"started_at,omitempty"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

func NormalizeWorkerHistoryScope(scope string) (string, bool) {
	switch strings.TrimSpace(scope) {
	case "", WorkerHistoryHistorical:
		return WorkerHistoryHistorical, true
	case WorkerHistoryCurrent, WorkerHistoryAll:
		return strings.TrimSpace(scope), true
	default:
		return "", false
	}
}

func clipWorkerText(s string) string {
	if utf8.RuneCountInString(s) <= workerHistoryOutputMax {
		return s
	}
	return string([]rune(s)[:workerHistoryOutputMax]) + "…"
}

// WorkerHistory lists intent workers across revisions so archived execution
// results remain queryable after a goal or description revision.
func (es *ExplorationStore) WorkerHistory(ctx context.Context, f WorkerHistoryFilter) ([]WorkerHistoryItem, bool, error) {
	scope, ok := NormalizeWorkerHistoryScope(f.Scope)
	if !ok {
		return nil, false, ErrInvalidWorkerHistoryScope
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	var current int64
	if err := es.store.pool.QueryRowContext(ctx, `SELECT revision FROM public.explorations WHERE id=$1`, es.expID).Scan(&current); err != nil {
		if err == sql.ErrNoRows {
			return []WorkerHistoryItem{}, false, nil
		}
		return nil, false, err
	}
	args := []any{es.expID, current, scope}
	conds := []string{"TRUE"}
	if f.Before > 0 {
		args = append(args, f.Before)
		conds = append(conds, fmt.Sprintf("intent_id<$%d", len(args)))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		args = append(args, q, "%"+likeEscape(q)+"%")
		exact, like := len(args)-1, len(args)
		conds = append(conds, fmt.Sprintf(`(
			intent_id::text=$%d
			OR owner ILIKE $%d
			OR state ILIKE $%d
			OR summary ILIKE $%d
			OR detail ILIKE $%d
			OR blocked_reason ILIKE $%d
			OR output ILIKE $%d
			OR last_error ILIKE $%d
			OR latest ILIKE $%d
		)`, exact, like, like, like, like, like, like, like, like))
	}
	args = append(args, limit+1)
	query := fmt.Sprintf(`
		SELECT intent_id, revision, attempt_id, owner, state, summary, detail, blocked_reason,
			output, last_error, latest, steps, is_current, started_at, finished_at, completed_at, created_at
		FROM (
			SELECT n.id AS intent_id, n.revision, coalesce(n.attempt_id,0) AS attempt_id, n.owner, n.state,
				coalesce(n.payload->>'summary','') AS summary,
				coalesce(n.payload->>'detail','') AS detail,
				n.blocked_reason,
				coalesce(s.output,'') AS output,
				coalesce(s.last_error,'') AS last_error,
				coalesce(s.latest,'') AS latest,
				coalesce(s.steps,0) AS steps,
				n.revision=$2 AS is_current,
				a.started_at, a.finished_at, n.completed_at, n.created_at
			FROM public.exploration_nodes n
			LEFT JOIN LATERAL (
				WITH steps AS (
					SELECT id, kind, summary, detail, is_error
					FROM public.task_activities
					WHERE exploration_id=$1 AND intent_id=n.id AND kind NOT IN ('usage','model')
				)
				SELECT count(*)::int AS steps,
					coalesce((SELECT summary FROM steps ORDER BY id DESC LIMIT 1),'') AS latest,
					coalesce((SELECT coalesce(nullif(detail,''),summary) FROM steps WHERE kind IN ('result','text') ORDER BY id DESC LIMIT 1),'') AS output,
					coalesce((SELECT summary FROM steps WHERE is_error ORDER BY id DESC LIMIT 1),'') AS last_error
				FROM steps
			) s ON true
			LEFT JOIN LATERAL (
				SELECT started_at, finished_at
				FROM public.exploration_attempts
				WHERE intent_id=n.id
				ORDER BY id DESC LIMIT 1
			) a ON true
			WHERE n.exploration_id=$1 AND n.kind='intent'
			  AND (
				$3='all'
				OR ($3='current' AND n.revision=$2)
				OR ($3='historical' AND n.revision<$2)
			  )
		) workers
		WHERE %s
		ORDER BY intent_id DESC
		LIMIT $%d
	`, strings.Join(conds, " AND "), len(args))
	rows, err := es.store.pool.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []WorkerHistoryItem{}
	for rows.Next() {
		var item WorkerHistoryItem
		var started, finished, completed sql.NullTime
		if err := rows.Scan(
			&item.IntentID, &item.Revision, &item.AttemptID, &item.Owner, &item.State, &item.Summary, &item.Detail, &item.BlockedReason,
			&item.Output, &item.LastError, &item.Latest, &item.Steps, &item.Current, &started, &finished, &completed, &item.CreatedAt,
		); err != nil {
			return nil, false, err
		}
		if started.Valid {
			item.StartedAt = &started.Time
		}
		if finished.Valid {
			item.FinishedAt = &finished.Time
		}
		if completed.Valid {
			item.CompletedAt = &completed.Time
		}
		item.Output = clipWorkerText(item.Output)
		item.LastError = clipWorkerText(item.LastError)
		item.Latest = clipWorkerText(item.Latest)
		item.Detail = clipWorkerText(item.Detail)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}
