package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/internal/artifactgit"
)

// Return identifiers only. Dispatch rechecks state and eligibility in the
// transaction that also records the slot and allocates the execution.
func (s *AegissStore) DueTaskTriggers(ctx context.Context, now time.Time) ([][2]int64, error) {
	rows, err := s.pool.QueryContext(ctx, `
		SELECT project_id, id
		FROM public.workbench_triggers g
		WHERE enabled AND kind IN ('schedule','continuous')
		  AND (
		      (next_slot IS NOT NULL AND next_slot <= $1)
		      OR EXISTS (SELECT FROM public.research_fires f WHERE f.trigger_id = g.id AND f.state = 'waiting')
		  )
		ORDER BY coalesce(next_slot, '-infinity'::timestamptz), id`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids [][2]int64
	for rows.Next() {
		var pair [2]int64
		if err = rows.Scan(&pair[0], &pair[1]); err != nil {
			return nil, err
		}
		ids = append(ids, pair)
	}
	return ids, rows.Err()
}

func (s *AegissStore) TaskAutomation(ctx context.Context, p, root int64) (json.RawMessage, error) {
	var raw json.RawMessage
	err := s.pool.QueryRowContext(ctx, `SELECT jsonb_build_object('triggers',coalesce((
 SELECT jsonb_agg(jsonb_build_object('id',g.id,'revision',g.revision,'enabled',g.enabled,'config',g.config,'next_at',g.next_slot) ORDER BY g.id)
 FROM public.workbench_triggers g WHERE g.project_id=$1 AND g.root_id=$2),'[]'),
 'fires',coalesce((SELECT jsonb_agg(to_jsonb(h) ORDER BY h.id DESC) FROM (
 SELECT f.id,f.trigger_id,f.exploration_id,f.source_execution_id,f.created_at,f.state,f.reason,
 count(c.id) calls,coalesce(sum(c.input_tokens+c.output_tokens),0) tokens,
 count(c.id) FILTER (WHERE c.state<>'settled') AS estimated,
 CASE WHEN bool_and(c.cost_micros IS NOT NULL AND c.state='settled') THEN sum(c.cost_micros) END AS cost_micros
 FROM public.research_fires f JOIN public.workbench_triggers g ON g.id=f.trigger_id AND g.project_id=f.project_id
 LEFT JOIN public.research_call_charges c ON c.fire_id=f.id
 WHERE g.project_id=$1 AND g.root_id=$2 GROUP BY f.id ORDER BY f.id DESC LIMIT 100) h),'[]'))`, p, root).Scan(&raw)
	return raw, err
}

func (s *AegissStore) OwnsTaskTrigger(ctx context.Context, p, root, id int64) error {
	return s.pool.QueryRowContext(ctx, `SELECT id FROM public.workbench_triggers WHERE project_id=$1 AND root_id=$2 AND id=$3`, p, root, id).Scan(&id)
}

func (s *AegissStore) ExecutionDiff(ctx context.Context, p int64, key string, from, to int64) (string, error) {
	if from <= 0 || to <= 0 || from == to {
		return "", ErrResearch
	}
	items, err := s.WorkbenchExecutions(ctx, p, key)
	if err != nil {
		return "", err
	}
	show := func(id int64) ([]byte, error) {
		for _, item := range items {
			if item.ExplorationID == nil || *item.ExplorationID != id {
				continue
			}
			var report strings.Builder
			fmt.Fprintf(&report, "Status %s\n%s\n", item.Status, item.Summary)
			if item.Handoff != nil {
				fmt.Fprintf(&report, "\n[Handoff]\nfulfilled=%t\nprogress=%s\n", item.Handoff.GoalFulfilled, item.Handoff.ProgressSummary)
				if item.Handoff.NextActions != "" {
					fmt.Fprintf(&report, "next_actions=%s\n", item.Handoff.NextActions)
				}
				if len(item.Handoff.PersistentState) > 0 {
					fmt.Fprintf(&report, "persistent_state=%s\n", string(item.Handoff.PersistentState))
				}
			}
			rows, err := s.pool.QueryContext(ctx, `SELECT d.name,d.digest,d.content FROM public.exploration_deliveries d JOIN public.explorations e ON e.id=d.exploration_id WHERE e.project_id=$1 AND e.id=$2 AND e.revision=d.revision ORDER BY d.name,d.digest`, p, id)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			for rows.Next() {
				var name, digest string
				var content []byte
				if err = rows.Scan(&name, &digest, &content); err != nil {
					return nil, err
				}
				fmt.Fprintf(&report, "\n%q %d bytes sha256=%s\n", name, len(content), digest)
				if len(content) > 0 && len(content) <= 65536 && utf8.Valid(content) && !strings.ContainsRune(string(content), 0) &&
					(strings.HasSuffix(strings.ToLower(name), ".md") || strings.HasSuffix(strings.ToLower(name), ".txt") || strings.HasSuffix(strings.ToLower(name), ".json")) {
					report.Write(content)
					if content[len(content)-1] != '\n' {
						report.WriteByte('\n')
					}
				}
			}
			return []byte(report.String()), rows.Err()
		}
		return nil, sql.ErrNoRows
	}
	a, err := show(from)
	if err != nil {
		return "", err
	}
	b, err := show(to)
	if err != nil {
		return "", err
	}
	return artifactgit.Diff(ctx, a, b)
}
