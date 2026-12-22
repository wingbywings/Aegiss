package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Use the same decision in planner preflight and in the final task transaction.
// Scheduled periods never advance the series baseline or publish automatically.
func scheduledOutcome(ctx context.Context, tx *sql.Tx, task int64, save bool) error {
	var fire, source, version int64
	var previous, raw []byte
	var available, pending bool
	err := tx.QueryRowContext(ctx, `SELECT f.id,f.source_version_id,p.data,coalesce(p.status='confirmed' AND p.withdrawn_at IS NULL,false),coalesce(v.id,0),v.data,
 EXISTS(SELECT FROM public.approval_requests a WHERE a.exploration_id=e.id AND a.status='pending')
 FROM public.research_fires f JOIN public.explorations e ON e.id=f.exploration_id
 LEFT JOIN public.research_versions p ON p.id=f.source_version_id
 LEFT JOIN LATERAL(SELECT id,data,status,withdrawn_at FROM public.research_versions WHERE period_id=f.period_id AND revision=e.revision ORDER BY id DESC LIMIT 1)v
 ON v.status='validated' AND v.withdrawn_at IS NULL WHERE e.id=$1`, task).Scan(&fire, &source, &previous, &available, &version, &raw, &pending)
	if errors.Is(err, sql.ErrNoRows) {
		// Manual research also needs its current result before the final proof.
		var blocked bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(
   SELECT FROM public.research_periods p JOIN public.explorations e ON e.id=p.exploration_id
   WHERE e.id=$1 AND NOT coalesce((SELECT v.status='validated' AND v.withdrawn_at IS NULL
    FROM public.research_versions v WHERE v.period_id=p.id AND v.revision=e.revision ORDER BY v.id DESC LIMIT 1),false))`, task).Scan(&blocked); err != nil {
			return err
		}
		if blocked {
			return proofError("research_unvalidated", "research requires a validated result for this revision; inspect research_status and correct research_submit")
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !available {
		return ErrResearchWithdrawn
	}
	if pending || version == 0 {
		return proofError("research_pending", "scheduled research needs a validated current result and resolved approvals")
	}
	var old, next ResearchSnapshot
	if json.Unmarshal(previous, &old) != nil || json.Unmarshal(raw, &next) != nil {
		return ErrResearch
	}
	diff := DiffResearch(old, next, source, version)
	changed, missing := false, false
	for _, item := range diff.Items {
		switch item.Kind {
		case "unchanged":
		case "not_returned", "unverified", "inaccessible", "missing", "not_applicable":
			missing = true
		default:
			changed = true
		}
	}
	// Validate all receipts in one snapshot. A claimed "ok" without a current
	// successful attempt cannot produce a quiet no-change summary.
	rows, err := tx.QueryContext(ctx, `SELECT r.id,r.tool,r.target,r.request_target
 FROM public.execution_receipts r
 JOIN public.explorations e ON e.id=r.exploration_id AND e.revision=r.revision
 JOIN public.exploration_attempts a ON a.id=r.attempt_id AND a.state='done'
 JOIN public.exploration_nodes n ON n.id=a.intent_id AND n.attempt_id=a.id AND n.state='done'
 WHERE e.id=$1 AND r.state='ok' AND (r.tool<>'WebFetch' OR r.http_status BETWEEN 200 AND 299)`, task)
	if err != nil {
		return err
	}
	defer rows.Close()
	type receiptRef struct {
		tool, target, request string
	}
	receipts := map[int64]receiptRef{}
	for rows.Next() {
		var id int64
		var rec receiptRef
		if err = rows.Scan(&id, &rec.tool, &rec.target, &rec.request); err != nil {
			return err
		}
		receipts[id] = rec
	}
	if err = rows.Err(); err != nil {
		return err
	}
	var frozen FrozenResearchInput
	var frozenRaw []byte
	if err = tx.QueryRowContext(ctx, `SELECT frozen_input FROM public.research_periods WHERE exploration_id=$1`, task).Scan(&frozenRaw); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_ = json.Unmarshal(frozenRaw, &frozen)
	sources := map[string]ResearchSourceRef{}
	for _, src := range frozen.Scope.Sources {
		sources[src.ID] = src
	}
	checked := map[string]bool{}
	for _, check := range next.Checks {
		rec, ok := receipts[check.ReceiptID]
		if !ok || check.Status != "ok" {
			missing = true
			continue
		}
		if url := sources[check.SourceID].URL; url != "" && (rec.tool != "WebFetch" || !researchReceiptMatchesURL(url, rec.target, rec.request)) {
			missing = true
			continue
		}
		checked[check.SourceID] = true
	}
	if len(checked) == 0 {
		missing = true
	}
	for _, src := range frozen.Scope.Sources {
		if src.Required && !checked[src.ID] {
			missing = true
		}
	}
	type key struct{ product, metric string }
	seen := map[key]ResearchMetric{}
	for _, p := range next.Products {
		for _, m := range p.Metrics {
			if !needsCurrentEvidence(m) {
				continue
			}
			valid := false
			for _, rid := range m.Evidence.ReceiptIDs {
				rec, ok := receipts[rid]
				if !ok {
					continue
				}
				if m.Source.URL != "" && rec.tool == "WebFetch" && !researchReceiptMatchesURL(m.Source.URL, rec.target, rec.request) {
					continue
				}
				valid = true
			}
			if !valid {
				if m.Required {
					return fmt.Errorf("%w: invalid evidence for %s/%s", ErrResearch, p.ID, m.ID)
				}
				missing = true
				continue
			}
			if m.Source.ID != "" && sources[m.Source.ID].Required && !checked[m.Source.ID] {
				missing = true
			}
			seen[key{p.ID, m.ID}] = m
		}
	}
	for _, p := range old.Products {
		for _, m := range p.Metrics {
			if !m.Required || p.Status == "removed" {
				continue
			}
			current, ok := seen[key{p.ID, m.ID}]
			if !ok || !current.Required || m.Source.URL != "" && current.Source.URL == "" {
				return fmt.Errorf("%w: required metric %s/%s needs current evidence", ErrResearch, p.ID, m.ID)
			}
		}
	}
	if !save {
		return nil
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.research_fires SET result_version_id=$2 WHERE id=$1`, fire, version); err != nil {
		return err
	}
	if missing {
		if err = addNotice(ctx, tx, fire, "missing", "gaps", "evidence_incomplete"); err != nil {
			return err
		}
	}
	if changed {
		return addNotice(ctx, tx, fire, "change", "changes", "review_changes")
	}
	if !missing {
		return addNotice(ctx, tx, fire, "summary", "unchanged", "no_change")
	}
	return nil
}

type ResearchDashboard struct {
	Plans  []ResearchPlan    `json:"plans"`
	Fires  []json.RawMessage `json:"fires"`
	Inbox  []json.RawMessage `json:"inbox"`
	Unread int               `json:"unread"`
}

func (s *AegissStore) ResearchDashboard(ctx context.Context, project int64, before int64) (ResearchDashboard, error) {
	d := ResearchDashboard{Plans: []ResearchPlan{}, Fires: []json.RawMessage{}, Inbox: []json.RawMessage{}}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+planCols+` FROM public.research_plans WHERE project_id=$1 ORDER BY id DESC`, project)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanResearchPlan(rows)
		if err != nil {
			return d, err
		}
		if !p.Enabled && (p.Config.Interval != nil || p.Next.Before(time.Now())) {
			p.Preview, err = p.Config.Preview(time.Now())
			if err != nil {
				return d, err
			}
			p.Next = p.Preview[0]
		}
		d.Plans = append(d.Plans, p)
	}
	if err = rows.Err(); err != nil {
		return d, err
	}
	if err = s.pool.QueryRowContext(ctx, `SELECT count(*) FROM public.research_inbox WHERE project_id=$1 AND read_at IS NULL AND category<>'summary'`, project).Scan(&d.Unread); err != nil {
		return d, err
	}
	read := func(dest *[]json.RawMessage, q string, args ...any) error {
		rows, err := s.pool.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw json.RawMessage
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			*dest = append(*dest, raw)
		}
		return rows.Err()
	}
	err = read(&d.Fires, `SELECT to_jsonb(t) FROM (
 SELECT f.id,f.plan_id,f.plan_revision,f.slot,f.created_at,f.state,f.reason,f.exploration_id,f.period_id,f.source_version_id,f.result_version_id,
 f.deadline_unix,e.status AS task_status,f.config->'limits' AS limits,c.*
 FROM public.research_fires f LEFT JOIN public.explorations e ON e.id=f.exploration_id
 CROSS JOIN LATERAL(SELECT count(*) AS calls,coalesce(sum(input_tokens+output_tokens),0) AS tokens,
 count(*) FILTER (WHERE state<>'settled') AS estimated,
 CASE WHEN bool_and(cost_micros IS NOT NULL AND state='settled') THEN sum(cost_micros) END AS cost_micros
 FROM public.research_call_charges WHERE fire_id=f.id)c WHERE f.project_id=$1 ORDER BY f.id DESC LIMIT 100)t`, project)
	if err != nil {
		return d, err
	}
	err = read(&d.Inbox, `SELECT to_jsonb(i)||jsonb_build_object('plan_id',f.plan_id,'series_id',p.series_id,'exploration_id',f.exploration_id,'version_id',f.result_version_id,'source_version_id',f.source_version_id)
 FROM public.research_inbox i JOIN public.research_fires f ON f.id=i.fire_id JOIN public.research_plans p ON p.id=f.plan_id
 WHERE i.project_id=$1 AND ($2::bigint=0 OR i.id<$2) ORDER BY i.id DESC LIMIT 100`, project, before)
	return d, err
}

func (s *AegissStore) ReadResearchNotice(ctx context.Context, project, id int64) error {
	var read int64
	return s.pool.QueryRowContext(ctx, `UPDATE public.research_inbox SET read_at=coalesce(read_at,now()) WHERE project_id=$1 AND id=$2 RETURNING id`, project, id).Scan(&read)
}
