package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// promoteResearchVersionAuto advances a validated result into confirmed baseline
// when the period's scope uses advancement_mode = "auto".
func promoteResearchVersionAuto(ctx context.Context, tx *sql.Tx, project, seriesID, versionID int64) error {
	var prevBaseline sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT baseline_version_id FROM public.research_series WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, seriesID).Scan(&prevBaseline); err != nil {
		return err
	}
	if prevBaseline.Valid && prevBaseline.Int64 == versionID {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.research_versions SET status='confirmed', accepted_at=coalesce(accepted_at, clock_timestamp())
 WHERE project_id=$1 AND series_id=$2 AND id=$3 AND status IN ('validated','accepted') AND withdrawn_at IS NULL`, project, seriesID, versionID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.research_series SET baseline_version_id=$3 WHERE project_id=$1 AND id=$2`, project, seriesID, versionID); err != nil {
		return err
	}
	var prevArg any
	if prevBaseline.Valid {
		prevArg = prevBaseline.Int64
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO public.research_baseline_events(project_id,series_id,version_id,previous_version_id,action,operator,reason)
 VALUES($1,$2,$3,$4,'confirm','auto','auto_advance') ON CONFLICT (series_id, version_id) WHERE action='confirm' DO NOTHING`, project, seriesID, versionID, prevArg); err != nil {
		return err
	}
	if !prevBaseline.Valid {
		if err := anchorWaitingPlans(ctx, tx, project, seriesID, time.Now()); err != nil {
			return err
		}
	}
	return nil
}

// scheduledOutcome checks research completion evidence inside the settlement transaction.
// When save is true and advancement_mode is "auto", it also promotes the validated version.
func scheduledOutcome(ctx context.Context, tx *sql.Tx, task int64, save bool) error {
	var fire, source, version int64
	var project, seriesID int64
	var previous, raw, frozenRaw []byte
	var available, pending bool
	err := tx.QueryRowContext(ctx, `SELECT f.id,f.project_id,p2.series_id,coalesce(f.source_version_id,0),p.data,
 (f.source_version_id IS NULL OR coalesce(p.status IN ('validated','accepted','confirmed') AND p.withdrawn_at IS NULL,false)),
 coalesce(v.id,0),v.data,p2.frozen_input,
 EXISTS(SELECT FROM public.approval_requests a WHERE a.exploration_id=e.id AND a.status='pending')
 FROM public.research_fires f
 JOIN public.explorations e ON e.id=f.exploration_id
 JOIN public.research_periods p2 ON p2.id=f.period_id
 LEFT JOIN public.research_versions p ON p.id=f.source_version_id
 LEFT JOIN LATERAL(SELECT id,data,status,withdrawn_at FROM public.research_versions WHERE period_id=f.period_id AND revision=e.revision ORDER BY id DESC LIMIT 1)v
 ON v.status IN ('validated','accepted','confirmed') AND v.withdrawn_at IS NULL WHERE e.id=$1`, task).Scan(&fire, &project, &seriesID, &source, &previous, &available, &version, &raw, &frozenRaw, &pending)
	if errors.Is(err, sql.ErrNoRows) {
		var mProject, mSeries, mVersion int64
		var mFrozen []byte
		mErr := tx.QueryRowContext(ctx, `SELECT p.project_id,p.series_id,coalesce(v.id,0),p.frozen_input
 FROM public.research_periods p
 JOIN public.explorations e ON e.id=p.exploration_id
 LEFT JOIN LATERAL(SELECT id,status,withdrawn_at FROM public.research_versions WHERE period_id=p.id AND revision=e.revision ORDER BY id DESC LIMIT 1)v
 ON v.status IN ('validated','accepted','confirmed') AND v.withdrawn_at IS NULL
 WHERE e.id=$1`, task).Scan(&mProject, &mSeries, &mVersion, &mFrozen)
		if errors.Is(mErr, sql.ErrNoRows) {
			return nil
		}
		if mErr != nil {
			return mErr
		}
		if mVersion == 0 {
			return proofError("research_unvalidated", "research requires a validated result for this revision; inspect research_status and correct research_submit")
		}
		if save {
			var frozen FrozenResearchInput
			_ = json.Unmarshal(mFrozen, &frozen)
			if frozen.Scope.EffectiveAdvancement() == ResearchAdvanceAuto {
				return promoteResearchVersionAuto(ctx, tx, mProject, mSeries, mVersion)
			}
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
	var next ResearchSnapshot
	if json.Unmarshal(raw, &next) != nil {
		return ErrResearch
	}
	var frozen FrozenResearchInput
	_ = json.Unmarshal(frozenRaw, &frozen)

	changed, missing := false, false
	if source > 0 && len(previous) > 0 {
		var old ResearchSnapshot
		if json.Unmarshal(previous, &old) == nil {
			diff := DiffResearch(old, next, source, version, frozen.Scope.RecordKey)
			if diff.Summary.Added+diff.Summary.Removed+diff.Summary.Changed > 0 || old.Headline != next.Headline {
				changed = true
			}
		}
	} else {
		changed = true
	}

	rows, err := tx.QueryContext(ctx, `SELECT r.id,r.tool,r.target,r.request_target,r.http_status
 FROM public.execution_receipts r
 JOIN public.explorations e ON e.id=r.exploration_id AND e.revision=r.revision
 JOIN public.exploration_attempts a ON a.id=r.attempt_id AND a.state='done'
 JOIN public.exploration_nodes n ON n.id=a.intent_id AND n.attempt_id=a.id AND n.state='done'
 WHERE e.id=$1 AND r.state='ok' AND (r.tool<>'WebFetch' OR r.http_status BETWEEN 200 AND 299)
 AND (r.http_status IS NULL OR r.http_status BETWEEN 200 AND 299)`, task)
	if err != nil {
		return err
	}
	defer rows.Close()
	type receiptRef struct {
		tool, target, request string
		httpStatus            *int
	}
	receipts := map[int64]receiptRef{}
	for rows.Next() {
		var id int64
		var rec receiptRef
		if err = rows.Scan(&id, &rec.tool, &rec.target, &rec.request, &rec.httpStatus); err != nil {
			return err
		}
		receipts[id] = rec
	}
	if err = rows.Err(); err != nil {
		return err
	}

	sources := map[string]ResearchSourceRef{}
	hasRequiredSource := false
	hasWaivedSource := false
	for _, src := range frozen.Scope.Sources {
		sources[src.ID] = src
		if src.NeedsCheck() {
			hasRequiredSource = true
		}
		if src.Required && src.Waived {
			hasWaivedSource = true
		}
	}
	checked := map[string]bool{}
	for _, check := range next.Checks {
		rec, ok := receipts[check.ReceiptID]
		if !ok || check.Status != "ok" {
			missing = true
			continue
		}
		if src, hasSrc := sources[check.SourceID]; hasSrc && src.NeedsCheck() {
			if !researchReceiptMatchesSource(src, rec.tool, rec.target, rec.request, rec.httpStatus) {
				missing = true
				continue
			}
		} else if src, hasSrc := sources[check.SourceID]; hasSrc && src.URL != "" && rec.tool == "WebFetch" && !researchReceiptMatchesURL(src.URL, rec.target, rec.request) {
			missing = true
			continue
		}
		checked[check.SourceID] = true
	}
	if hasRequiredSource && len(checked) == 0 {
		missing = true
	}
	if hasWaivedSource {
		missing = true
	}
	for _, src := range frozen.Scope.Sources {
		if src.NeedsCheck() && !checked[src.ID] {
			missing = true
		}
	}
	if !save {
		return nil
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.research_fires SET result_version_id=$2 WHERE id=$1`, fire, version); err != nil {
		return err
	}
	if frozen.Scope.EffectiveAdvancement() == ResearchAdvanceAuto {
		if err = promoteResearchVersionAuto(ctx, tx, project, seriesID, version); err != nil {
			return err
		}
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
	if err = s.pool.QueryRowContext(ctx, `SELECT count(*) FROM public.research_inbox i JOIN public.research_fires f ON f.id=i.fire_id WHERE i.project_id=$1 AND f.plan_id IS NOT NULL AND i.read_at IS NULL AND i.category<>'summary'`, project).Scan(&d.Unread); err != nil {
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
 FROM public.research_call_charges WHERE fire_id=f.id)c WHERE f.project_id=$1 AND f.plan_id IS NOT NULL ORDER BY f.id DESC LIMIT 100)t`, project)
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
