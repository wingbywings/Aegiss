package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/wingbywings/Aegiss/internal/objective"
)

type ResearchLimits struct {
	Calls      int64 `json:"calls"`
	Tokens     int64 `json:"tokens"`
	Micros     int64 `json:"micros"`
	Workers    int   `json:"workers"`
	Concurrent int   `json:"concurrent"`
	Minutes    int   `json:"minutes"`
}

type ResearchPlanConfig struct {
	Interval     *ResearchInterval  `json:"interval,omitempty"`
	Template     string             `json:"template"`
	Instructions string             `json:"instructions"`
	Schedule     objective.Schedule `json:"schedule"`
	Baseline     string             `json:"baseline"`
	Version      int64              `json:"version,omitempty"`
	Approval     string             `json:"approval"`
	Limits       ResearchLimits     `json:"limits"`
}

type ResearchPlan struct {
	ID                 int64              `json:"id"`
	Project            int64              `json:"project_id"`
	Series             int64              `json:"series_id"`
	Revision           int64              `json:"revision"`
	Enabled            bool               `json:"enabled"`
	Next               time.Time          `json:"next_slot,omitzero"`
	WaitingForBaseline bool               `json:"waiting_for_baseline"`
	Config             ResearchPlanConfig `json:"config"`
	Preview            []time.Time        `json:"preview"`
}

func (c ResearchPlanConfig) Preview(now time.Time) ([]time.Time, error) {
	l := c.Limits
	if c.Template != ResearchTemplateGeneral || len(c.Instructions) > 4000 || !c.validSchedule() ||
		(c.Baseline != "latest" && c.Baseline != "none" && c.Baseline != "fixed") ||
		((c.Baseline == "latest" || c.Baseline == "none") && c.Version != 0) ||
		(c.Baseline == "fixed" && c.Version < 1) ||
		c.Approval != "manual" && c.Approval != "review" ||
		(l.Calls != 0 && (l.Calls < 2 || l.Calls > 10000)) || (l.Tokens != 0 && (l.Tokens < 4096 || l.Tokens > 1000000000)) || l.Micros < 0 || l.Micros > 1000000000000 ||
		l.Workers < 1 || l.Workers > MaxExplorationWorkers || l.Concurrent < 1 || l.Concurrent > 32 || (l.Minutes != 0 && (l.Minutes < 1 || l.Minutes > 10080)) {
		return nil, ErrResearch
	}
	first, err := c.next(now)
	if err != nil {
		return nil, ErrResearch
	}
	return c.previewFrom(first)
}

func (c ResearchPlanConfig) previewFrom(first time.Time) ([]time.Time, error) {
	slots := []time.Time{first.UTC()}
	for len(slots) < 3 {
		next, err := c.next(slots[len(slots)-1])
		if err != nil {
			return nil, ErrResearch
		}
		slots = append(slots, next)
	}
	return slots, nil
}

const planCols = "id,project_id,series_id,revision,enabled,next_slot,config"

func scanResearchPlan(row aegissScanner) (ResearchPlan, error) {
	var p ResearchPlan
	var raw []byte
	var slot sql.NullTime
	if err := row.Scan(&p.ID, &p.Project, &p.Series, &p.Revision, &p.Enabled, &slot, &raw); err != nil {
		return p, err
	}
	if err := json.Unmarshal(raw, &p.Config); err != nil {
		return p, err
	}
	var err error
	if !p.Config.validSchedule() {
		return p, ErrResearch
	}
	if !slot.Valid {
		if p.Enabled && p.Config.Baseline != "latest" {
			return p, ErrResearch
		}
		p.WaitingForBaseline = p.Enabled
		p.Preview = []time.Time{}
		return p, nil
	}
	p.Next = slot.Time
	p.Preview, err = p.Config.previewFrom(p.Next)
	return p, err
}

var errNoBaseline = errors.New("research baseline not set")

// Lock the series before assigning a period number or selecting its baseline.
func (p ResearchPlan) source(ctx context.Context, tx *sql.Tx) (int64, error) {
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(baseline_version_id,0) FROM public.research_series WHERE project_id=$1 AND id=$2 AND template=$3 FOR UPDATE`, p.Project, p.Series, p.Config.Template).Scan(&id); err != nil {
		return 0, err
	}
	if p.Config.Baseline == "none" {
		return 0, nil
	}
	if p.Config.Baseline == "fixed" {
		id = p.Config.Version
	} else if id == 0 {
		return 0, errNoBaseline
	}
	var exists int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM public.research_versions WHERE project_id=$1 AND series_id=$2 AND id=$3 AND status IN ('validated','accepted','confirmed') AND withdrawn_at IS NULL FOR SHARE`, p.Project, p.Series, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrResearchWithdrawn
	}
	return id, err
}

// New drafts always start disabled. Editing preserves the current activation state.
func (s *AegissStore) SaveResearchPlan(ctx context.Context, p ResearchPlan, now time.Time) (ResearchPlan, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	saved, err := saveResearchPlan(ctx, tx, p, now)
	if err != nil {
		return p, err
	}
	return saved, tx.Commit()
}

func saveResearchPlan(ctx context.Context, tx *sql.Tx, p ResearchPlan, now time.Time) (ResearchPlan, error) {
	slots, err := p.Config.Preview(now)
	if err != nil {
		return p, err
	}
	raw, err := json.Marshal(p.Config)
	if err != nil {
		return p, err
	}
	if p.ID == 0 {
		p, err = scanResearchPlan(tx.QueryRowContext(ctx, `INSERT INTO public.research_plans(project_id,series_id,config,next_slot)
 SELECT project_id,id,$3,$4 FROM public.research_series WHERE project_id=$1 AND id=$2 RETURNING `+planCols, p.Project, p.Series, raw, slots[0]))
	} else {
		p, err = scanResearchPlan(tx.QueryRowContext(ctx, `UPDATE public.research_plans SET config=$4,next_slot=CASE WHEN enabled AND next_slot IS NULL THEN NULL ELSE $5::timestamptz END,revision=revision+1
 WHERE project_id=$1 AND id=$2 AND revision=$3 AND series_id=$6 AND enabled=$7 RETURNING `+planCols, p.Project, p.ID, p.Revision, raw, slots[0], p.Series, p.Enabled))
		if errors.Is(err, sql.ErrNoRows) {
			return p, ErrResearchConflict
		}
		if err == nil && p.Enabled {
			// The old queued fire has frozen inputs and must not be replayed under a new revision.
			_, err = tx.ExecContext(ctx, `UPDATE public.research_fires SET state='skipped',reason='plan_edited' WHERE plan_id=$1 AND state='waiting'`, p.ID)
		}
	}
	if err != nil {
		return p, err
	}
	// A first-period draft can be edited while its baseline is still pending.
	// A waiting edit keeps its NULL slot. Confirmation anchors the edited cadence.
	if !p.WaitingForBaseline && (p.Enabled || p.Config.Baseline == "fixed") {
		if _, err = p.source(ctx, tx); err != nil {
			return p, err
		}
	}
	return p, nil
}

func (s *AegissStore) SwitchResearchPlan(ctx context.Context, project, id, revision int64, enable bool, now time.Time) (ResearchPlan, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ResearchPlan{}, err
	}
	defer tx.Rollback()
	p, err := scanResearchPlan(tx.QueryRowContext(ctx, `SELECT `+planCols+` FROM public.research_plans WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id))
	if err != nil {
		return p, err
	}
	if p.Revision != revision || p.Enabled == enable {
		return p, ErrResearchConflict
	}
	slots, err := p.Config.Preview(now)
	if err != nil {
		return p, err
	}
	slot := sql.NullTime{Time: slots[0], Valid: true}
	if enable {
		if _, err = p.source(ctx, tx); errors.Is(err, errNoBaseline) {
			slot.Valid = false
		} else if err != nil {
			return p, err
		}
	}
	p, err = scanResearchPlan(tx.QueryRowContext(ctx, `UPDATE public.research_plans SET enabled=$3,revision=revision+1,next_slot=$4 WHERE project_id=$1 AND id=$2 RETURNING `+planCols, project, id, enable, slot))
	if err != nil {
		return p, err
	}
	if !enable {
		if _, err = tx.ExecContext(ctx, `UPDATE public.research_fires SET state='skipped',reason='plan_paused' WHERE plan_id=$1 AND state='waiting' AND slot IS NOT NULL`, id); err != nil {
			return p, err
		}
	}
	return p, tx.Commit()
}

type ResearchFire struct {
	Replay bool   `json:"replay,omitempty"`
	ID     int64  `json:"id"`
	Task   int64  `json:"exploration_id,omitempty"`
	State  string `json:"state"`
	Reason string `json:"reason"`
}

func (s *AegissStore) DueResearchPlans(ctx context.Context, now time.Time) ([][2]int64, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT project_id,id FROM public.research_plans p WHERE enabled AND next_slot IS NOT NULL AND
 (next_slot<=$1 OR EXISTS(SELECT FROM public.research_fires f WHERE f.plan_id=p.id AND f.state='waiting')) ORDER BY next_slot,id`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]int64
	for rows.Next() {
		var pair [2]int64
		if err = rows.Scan(&pair[0], &pair[1]); err != nil {
			return nil, err
		}
		out = append(out, pair)
	}
	return out, rows.Err()
}

func addNotice(ctx context.Context, tx *sql.Tx, fire int64, category, key, detail string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO public.research_inbox(project_id,fire_id,category,event_key,detail)
 SELECT project_id,id,$2,$3,$4 FROM public.research_fires WHERE id=$1 ON CONFLICT DO NOTHING`, fire, category, key, detail)
	return err
}

// A nonempty event is a manual trial with a caller-supplied idempotency key.
// The scheduler supplies no event and can only consume persisted due slots.
func (s *AegissStore) DispatchResearch(ctx context.Context, project, id, revision int64, event string, now time.Time) (ResearchFire, error) {
	return s.DispatchResearchWithInputs(ctx, project, id, revision, event, now, nil)
}

func (s *AegissStore) DispatchResearchWithInputs(ctx context.Context, project, id, revision int64, event string, now time.Time, inputs *TaskFileBatch) (ResearchFire, error) {
	var f ResearchFire
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return f, err
	}
	defer tx.Rollback()
	p, err := scanResearchPlan(tx.QueryRowContext(ctx, `SELECT `+planCols+` FROM public.research_plans WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id))
	if err != nil {
		return f, err
	}
	manual := event != ""
	if manual {
		if len(event) > 128 || strings.TrimSpace(event) == "" {
			return f, ErrResearch
		}
		event = "trial:" + event
		err = tx.QueryRowContext(ctx, `SELECT id,coalesce(exploration_id,0),state,reason FROM public.research_fires WHERE plan_id=$1 AND event_key=$2`, id, event).Scan(&f.ID, &f.Task, &f.State, &f.Reason)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return f, err
		}
		if revision != p.Revision {
			return f, ErrResearchConflict
		}
		if p.WaitingForBaseline {
			return f, ErrResearchConflict
		}
		if !p.Enabled && p.Config.Baseline == "latest" {
			var ready bool
			if err = tx.QueryRowContext(ctx, `SELECT baseline_version_id IS NOT NULL FROM public.research_series WHERE project_id=$1 AND id=$2`, project, p.Series).Scan(&ready); err != nil {
				return f, err
			}
			if !ready {
				return f, ErrResearchConflict
			}
		}
	} else if !p.Enabled || p.WaitingForBaseline {
		return f, nil
	}
	// Serialize admissions across plans sharing this project's concurrency cap.
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('research:'||$1::text,0))`, fmt.Sprint(project)); err != nil {
		return f, err
	}
	insert := func(slot *time.Time, key, state, reason string) (int64, error) {
		var fid int64
		err := tx.QueryRowContext(ctx, `INSERT INTO public.research_fires(project_id,plan_id,plan_revision,config,slot,event_key,state,reason)
 SELECT project_id,id,revision,config,$2,$3,$4,$5 FROM public.research_plans WHERE id=$1 RETURNING id`, id, slot, key, state, reason).Scan(&fid)
		return fid, err
	}
	if manual {
		f.ID, err = insert(nil, event, "waiting", "trial")
		if err != nil {
			return f, err
		}
	} else {
		if p.Config.Schedule.Misfire == "skip" {
			if _, err = tx.ExecContext(ctx, `UPDATE public.research_fires SET state='skipped',reason='window_closed' WHERE plan_id=$1 AND state='waiting' AND slot <= $2`, id, now.Add(-time.Duration(p.Config.Schedule.WindowMinutes)*time.Minute)); err != nil {
				return f, err
			}
		}
		slot := p.Next
		for !slot.After(now) {
			next, e := p.Config.next(slot)
			if e != nil {
				return f, e
			}
			state, reason := "waiting", "scheduled"
			switch {
			case !next.After(now):
				state, reason = "merged", "newer_slot"
			case !now.Before(p.Config.Schedule.End(slot)):
				if p.Config.Schedule.Misfire == "skip" {
					state, reason = "skipped", "window_closed"
				} else {
					reason = "catch_up"
				}
			}
			if state == "waiting" {
				if _, err = tx.ExecContext(ctx, `UPDATE public.research_fires SET state='merged',reason='newer_slot' WHERE plan_id=$1 AND state='waiting'`, id); err != nil {
					return f, err
				}
			}
			if _, err = insert(&slot, "slot:"+slot.UTC().Format(time.RFC3339), state, reason); err != nil {
				return f, err
			}
			slot = next
		}
		if !slot.Equal(p.Next) {
			if _, err = tx.ExecContext(ctx, `UPDATE public.research_plans SET next_slot=$2 WHERE id=$1`, id, slot); err != nil {
				return f, err
			}
		}
		err = tx.QueryRowContext(ctx, `SELECT id,reason FROM public.research_fires WHERE plan_id=$1 AND state='waiting' ORDER BY id DESC LIMIT 1`, id).Scan(&f.ID, &f.Reason)
		if errors.Is(err, sql.ErrNoRows) {
			return f, tx.Commit()
		}
		if err != nil {
			return f, err
		}
	}
	finish := func(state, reason string) (ResearchFire, error) {
		f.State, f.Reason = state, reason
		if _, err := tx.ExecContext(ctx, `UPDATE public.research_fires SET state=$2,reason=$3 WHERE id=$1`, f.ID, state, reason); err != nil {
			return f, err
		}
		return f, tx.Commit()
	}
	var count, cap int
	var busy bool
	err = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(min((f.config->'limits'->>'concurrent')::integer),$3),coalesce(bool_or(f.plan_id=$2),false)
 FROM public.research_fires f JOIN public.explorations e ON e.id=f.exploration_id WHERE f.project_id=$1 AND e.status IN ('open','paused')`, project, id, p.Config.Limits.Concurrent).Scan(&count, &cap, &busy)
	if err != nil {
		return f, err
	}
	if busy || count >= min(cap, p.Config.Limits.Concurrent) {
		reason := "project_limit"
		if busy {
			reason = "prior_active"
		}
		if manual {
			return finish("skipped", reason)
		}
		if f.Reason == reason {
			f.State = "waiting"
			return f, tx.Commit()
		}
		return finish("waiting", reason)
	}
	source, err := p.source(ctx, tx)
	if errors.Is(err, ErrResearchWithdrawn) || errors.Is(err, errNoBaseline) {
		if err = addNotice(ctx, tx, f.ID, "missing", "source", "source_unavailable"); err != nil {
			return f, err
		}
		if manual {
			return finish("skipped", "source_unavailable")
		}
		return finish("waiting", "source_unavailable")
	}
	if err != nil {
		return f, err
	}
	var frozen FrozenResearchInput
	var series *ResearchSeries
	var v *ResearchVersion
	if source == 0 {
		frozen, series, err = freezeIndependentInput(ctx, tx, project, p.Series, p.Config.Instructions)
	} else {
		in := ResearchContinue{ProjectID: project, SeriesID: p.Series, VersionID: source, ExtraRequirements: p.Config.Instructions, MaxWorkers: p.Config.Limits.Workers}
		frozen, series, v, err = freezeContinueInput(ctx, tx, in)
		if err == nil {
			frozen.BaselineVersionID = source
		}
	}
	if errors.Is(err, ErrDependencyUnavailable) || errors.Is(err, ErrDependencyInvalid) {
		if err = addNotice(ctx, tx, f.ID, "missing", "dependencies", "dependency_unavailable"); err != nil {
			return f, err
		}
		return finish("skipped", "dependency_unavailable")
	}
	if err != nil {
		return f, err
	}
	in := ResearchContinue{ProjectID: project, SeriesID: p.Series, VersionID: source, ExtraRequirements: p.Config.Instructions, MaxWorkers: p.Config.Limits.Workers}
	goal := fmt.Sprintf("执行「%s」第 %d 期研究，围绕目标与交付要求采集最新证据并提交成果。%s", series.Title, frozen.PeriodNo, in.ExtraRequirements)
	if len(frozen.Dependencies) > 0 {
		if _, err = tx.ExecContext(ctx, "SAVEPOINT research_inputs"); err != nil {
			return f, err
		}
	}
	exp, err := insertResearchExploration(ctx, tx, project, "Read research_context, execute the research objective and deliverable_spec, collect fresh receipts, and submit using research_submit (general_v1). In the main summary report, headline, and highlights, omit all process/intermediate data (save process details in a separate workspace file or next_period_notes if needed), retain only final decision-useful data, and write in plain, human-friendly language.", goal, in.MaxWorkers, false, frozen.Scope.TurboMode)
	if err != nil {
		return f, err
	}
	if err = installTaskInputs(ctx, tx, exp, frozen.Dependencies, inputs); err != nil {
		if len(frozen.Dependencies) == 0 || (!errors.Is(err, ErrDependencyImport) && !errors.Is(err, ErrDependencyUnavailable)) {
			return f, err
		}
		if _, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT research_inputs"); err != nil {
			return f, err
		}
		if err = addNotice(ctx, tx, f.ID, "missing", "dependencies", "dependency_import_failed"); err != nil {
			return f, err
		}
		return finish("skipped", "dependency_import_failed")
	}
	period, err := insertResearchPeriod(ctx, tx, *series, exp, frozen, v, "", "", in.ExtraRequirements)
	if err != nil {
		return f, err
	}
	var deadline int64
	if p.Config.Limits.Minutes > 0 {
		deadline = now.Add(time.Duration(p.Config.Limits.Minutes) * time.Minute).Unix()
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.explorations SET deadline_unix=$2 WHERE id=$1`, exp.ID, deadline); err != nil {
		return f, err
	}
	if p.Config.Approval == "review" {
		payload, _ := json.Marshal(map[string]any{"summary": goal, "acceptance": Acceptance{Review: true}, "root_requirement": true})
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.exploration_nodes(exploration_id,kind,state,origin,payload) VALUES($1,'goal','open','user',$2)`, exp.ID, payload); err != nil {
			return f, err
		}
	}
	f.Task = exp.ID
	var sourceVal any
	if source > 0 {
		sourceVal = source
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.research_fires SET exploration_id=$2,period_id=$3,source_version_id=$4,deadline_unix=$5,baseline_at_start=$6 WHERE id=$1`, f.ID, exp.ID, period.ID, sourceVal, deadline, series.BaselineVersionID); err != nil {
		return f, err
	}
	if manual {
		f.Reason = "trial"
	} else if f.Reason == "prior_active" || f.Reason == "project_limit" || f.Reason == "source_unavailable" {
		f.Reason = "deferred"
	}
	return finish("started", f.Reason)
}

// The caller holds the series lock. Starting every pending plan in this transaction
// prevents the scheduler from seeing a confirmed baseline with a stale due slot.
func anchorWaitingPlans(ctx context.Context, tx *sql.Tx, project, series int64, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT `+planCols+` FROM public.research_plans
 WHERE project_id=$1 AND series_id=$2 AND enabled AND next_slot IS NULL ORDER BY id FOR UPDATE`, project, series)
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending []ResearchPlan
	for rows.Next() {
		p, err := scanResearchPlan(rows)
		if err != nil {
			return err
		}
		pending = append(pending, p)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, p := range pending {
		next, err := p.Config.next(now)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE public.research_plans SET next_slot=$1,revision=revision+1 WHERE id=$2`, next, p.ID); err != nil {
			return err
		}
	}
	return nil
}
