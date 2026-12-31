package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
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
 SELECT f.id,f.trigger_id,f.exploration_id,f.exploration_revision,f.in_place,f.source_execution_id,f.created_at,f.state,f.reason,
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

func parseDiffSpec(raw string) (id, rev int64, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, 0, false
	}
	left, right, hasRev := strings.Cut(raw, ":")
	id, err := strconv.ParseInt(left, 10, 64)
	if err != nil || id <= 0 {
		return 0, 0, false
	}
	if !hasRev {
		return id, 0, true
	}
	rev, err = strconv.ParseInt(right, 10, 64)
	if err != nil || rev <= 0 {
		return 0, 0, false
	}
	return id, rev, true
}

func (s *AegissStore) ExecutionDiff(ctx context.Context, p int64, key string, from, to int64) (string, error) {
	if from <= 0 || to <= 0 || from == to {
		return "", ErrResearch
	}
	return s.ExecutionDiffBySpec(ctx, p, key, strconv.FormatInt(from, 10), strconv.FormatInt(to, 10))
}

func (s *AegissStore) ExecutionDiffBySpec(ctx context.Context, p int64, key, fromSpec, toSpec string) (string, error) {
	fromID, fromRev, ok1 := parseDiffSpec(fromSpec)
	toID, toRev, ok2 := parseDiffSpec(toSpec)
	if !ok1 || !ok2 || (fromID == toID && fromRev == toRev) {
		return "", ErrResearch
	}
	items, err := s.WorkbenchExecutions(ctx, p, key)
	if err != nil {
		return "", err
	}
	show := func(id, rev int64) ([]byte, error) {
		for _, item := range items {
			if item.ExplorationID == nil || *item.ExplorationID != id {
				continue
			}
			if rev > 0 && item.Revision != rev {
				continue
			}
			var report strings.Builder
			fmt.Fprintf(&report, "Status %s (r%d)\n%s\n", item.Status, item.Revision, item.Summary)
			if item.Handoff != nil {
				fmt.Fprintf(&report, "\n[Handoff]\nfulfilled=%t\nprogress=%s\n", item.Handoff.GoalFulfilled, item.Handoff.ProgressSummary)
				if item.Handoff.NextActions != "" {
					fmt.Fprintf(&report, "next_actions=%s\n", item.Handoff.NextActions)
				}
				if len(item.Handoff.PersistentState) > 0 {
					fmt.Fprintf(&report, "persistent_state=%s\n", string(item.Handoff.PersistentState))
				}
			}
			rows, err := s.pool.QueryContext(ctx, `SELECT d.name,d.digest,d.content FROM public.exploration_deliveries d JOIN public.explorations e ON e.id=d.exploration_id WHERE e.project_id=$1 AND d.exploration_id=$2 AND d.revision=$3 ORDER BY d.name,d.digest`, p, id, item.Revision)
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
	a, err := show(fromID, fromRev)
	if err != nil {
		return "", err
	}
	b, err := show(toID, toRev)
	if err != nil {
		return "", err
	}
	return artifactgit.Diff(ctx, a, b)
}
