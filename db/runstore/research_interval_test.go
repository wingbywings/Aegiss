package runstore

import (
	"errors"
	"testing"
	"time"
)

func TestP15IntervalPreview(t *testing.T) {
	c := m3Config()
	c.Schedule.Timezone = "America/New_York"
	c.Interval = &ResearchInterval{Unit: "days", Every: 1, At: "09:00"}
	start := time.Date(2026, 3, 6, 14, 0, 0, 0, time.UTC)
	if _, err := c.Preview(start); !errors.Is(err, ErrResearch) {
		t.Fatal("mixed schedules", err)
	}
	c.Schedule.At, c.Schedule.Weekdays = "", nil
	slots, err := c.Preview(start)
	requireP0(t, err)
	if slots[0].Hour() != 14 || slots[1].Hour() != 13 || slots[1].Sub(slots[0]) != 23*time.Hour {
		t.Fatal(slots)
	}
	c.Interval.At = "02:30"
	slots, err = c.Preview(start)
	requireP0(t, err)
	if slots[0].Day() != 7 || slots[1].Day() != 9 || slots[2].Day() != 10 {
		t.Fatal(slots)
	}
	start = time.Date(2026, 11, 1, 4, 30, 10, 0, time.UTC)
	c.Interval = &ResearchInterval{Unit: "hours", Every: 1}
	slots, err = c.Preview(start)
	requireP0(t, err)
	for i, slot := range slots {
		if !slot.Equal(start.Add(time.Duration(i+1) * time.Hour)) {
			t.Fatal(slots)
		}
	}
	for _, v := range []ResearchInterval{{Unit: "days", Every: 3}, {Unit: "days", Every: 3651, At: "09:00"}, {Unit: "days", Every: 2, At: "29:00"}, {Unit: "hours", Every: 1, At: "09:00"}, {Unit: "hours", Every: 87601}, {Unit: "hours", Every: 0}, {Unit: "minutes", Every: 15}} {
		c.Interval = &v
		if _, err := c.Preview(start); !errors.Is(err, ErrResearch) {
			t.Fatalf("accepted %#v", v)
		}
	}
}

func TestP15IntervalReschedule(t *testing.T) {
	ctx, s, p, _, _ := m3Plan(t, m3Config())
	now := time.Date(2027, 5, 1, 14, 3, 5, 0, time.UTC)
	p.Config.Schedule.At, p.Config.Schedule.Weekdays = "", nil
	p.Config.Interval = &ResearchInterval{Unit: "hours", Every: 2}
	stale := p
	p, err := s.SaveResearchPlan(ctx, p, now)
	requireP0(t, err)
	if !p.Enabled || !p.Next.Equal(now.Add(2*time.Hour)) || !p.Preview[2].Equal(now.Add(6*time.Hour)) {
		t.Fatal(p)
	}
	if _, err = s.SaveResearchPlan(ctx, stale, now); !errors.Is(err, ErrResearchConflict) {
		t.Fatal(err)
	}
	f, err := s.DispatchResearch(ctx, p.Project, p.ID, 0, "", p.Next.Add(8*time.Minute))
	requireP0(t, err)
	exp, err := s.GetExploration(ctx, f.Task)
	requireP0(t, err)
	if exp.ResearchPeriod != 2 {
		t.Fatal(exp)
	}
	d, err := s.ResearchDashboard(ctx, p.Project, 0)
	requireP0(t, err)
	if !d.Plans[0].Preview[0].Equal(p.Preview[1]) {
		t.Fatal("schedule drift", d.Plans)
	}
	wait, err := s.DispatchResearch(ctx, p.Project, p.ID, 0, "", p.Preview[1])
	requireP0(t, err)
	if wait.State != "waiting" {
		t.Fatal(wait)
	}
	p.Config.Interval = &ResearchInterval{Unit: "days", Every: 3, At: "09:00"}
	p, err = s.SaveResearchPlan(ctx, p, p.Preview[1])
	requireP0(t, err)
	if !p.Enabled || !p.Next.Equal(time.Date(2027, 5, 4, 9, 0, 0, 0, time.UTC)) {
		t.Fatal(p)
	}
	var state, reason, unit string
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT state,reason FROM public.research_fires WHERE id=$1`, wait.ID).Scan(&state, &reason))
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT config->'interval'->>'unit' FROM public.research_fires WHERE id=$1`, f.ID).Scan(&unit))
	after, err := s.GetExploration(ctx, f.Task)
	requireP0(t, err)
	if state != "skipped" || reason != "plan_edited" || unit != "hours" || after.Status != exp.Status {
		t.Fatal(state, reason, unit, after)
	}
	requireP0(t, s.SetExplorationStatus(ctx, f.Task, "cancelled", "done"))
	next, err := s.DispatchResearch(ctx, p.Project, p.ID, 0, "", p.Next.Add(-time.Minute))
	requireP0(t, err)
	if next.ID != 0 {
		t.Fatal("old fire replayed", next)
	}
	next, err = s.DispatchResearch(ctx, p.Project, p.ID, 0, "", p.Next)
	requireP0(t, err)
	if next.Task == 0 || next.Task == f.Task {
		t.Fatal(next)
	}
}

func TestP15ResearchTaskTags(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	in := ResearchStart{ProjectID: project, Title: "Tracking", Scope: m2Scope(1), Interval: &ResearchInterval{Unit: "days", Every: 3, At: "09:00"}, DraftTimezone: "UTC", Paused: true, RequestKey: "first"}
	_, _, exp, err := s.CreateResearch(ctx, in)
	requireP0(t, err)
	_, _, again, err := s.CreateResearch(ctx, in)
	requireP0(t, err)
	if exp.ResearchPeriod != 1 || again.ID != exp.ID || again.ResearchPeriod != 1 {
		t.Fatal(exp, again)
	}
	ordinary, err := s.CreateExploration(ctx, project, nil, "general", "连续研究", 1, 0)
	requireP0(t, err)
	tasks, err := s.ListExplorations(ctx, project)
	requireP0(t, err)
	got := map[int64]int{}
	for _, task := range tasks {
		got[task.ID] = task.ResearchPeriod
	}
	if len(got) != 2 || got[exp.ID] != 1 || got[ordinary.ID] != 0 {
		t.Fatal(got)
	}
	d, err := s.ResearchDashboard(ctx, project, 0)
	requireP0(t, err)
	if len(d.Plans) != 1 || d.Plans[0].Enabled || d.Plans[0].Config.Interval == nil || *d.Plans[0].Config.Interval != *in.Interval {
		t.Fatal(d.Plans)
	}
	p := d.Plans[0]
	p.Config.Interval = &ResearchInterval{Unit: "hours", Every: 6}
	p, err = s.SaveResearchPlan(ctx, p, time.Now())
	requireP0(t, err)
	if p.Enabled || p.Config.Interval.Every != 6 {
		t.Fatal(p)
	}
	if waiting, err := s.SwitchResearchPlan(ctx, project, p.ID, p.Revision, true, time.Now()); err != nil || !waiting.WaitingForBaseline {
		t.Fatal(waiting, err)
	}
	in.RequestKey = "invalid"
	in.DraftTimezone = "invalid"
	if _, _, _, err = s.CreateResearch(ctx, in); !errors.Is(err, ErrResearch) {
		t.Fatal(err)
	}
	all, err := s.ListResearch(ctx, project)
	requireP0(t, err)
	if len(all) != 1 {
		t.Fatal("invalid draft left a series", all)
	}
}

func TestResearchWaitingForBaseline(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	series, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "first", Scope: m2Scope(1)})
	requireP0(t, err)
	past := time.Now().Add(-72 * time.Hour)
	cfg := m3Config()
	cfg.Schedule.At, cfg.Schedule.Weekdays = "", nil
	cfg.Interval = &ResearchInterval{Unit: "hours", Every: 2}
	draft := ResearchPlan{Project: project, Series: series.ID, Config: cfg}
	enable := func() ResearchPlan {
		p, err := s.SaveResearchPlan(ctx, draft, past)
		requireP0(t, err)
		if _, err = s.DispatchResearch(ctx, project, p.ID, p.Revision, "not-ready", past); !errors.Is(err, ErrResearchConflict) {
			t.Fatal(err)
		}
		p, err = s.SwitchResearchPlan(ctx, project, p.ID, p.Revision, true, past)
		requireP0(t, err)
		if !p.Enabled || !p.WaitingForBaseline || !p.Next.IsZero() || len(p.Preview) != 0 {
			t.Fatal(p)
		}
		return p
	}
	p := enable()
	p.Config.Interval = &ResearchInterval{Unit: "hours", Every: 6}
	p, err = s.SaveResearchPlan(ctx, p, past)
	requireP0(t, err)
	if !p.WaitingForBaseline {
		t.Fatal(p)
	}
	other := enable()
	paused := enable()
	_, err = s.SwitchResearchPlan(ctx, project, paused.ID, paused.Revision, false, past)
	requireP0(t, err)
	if _, err = s.DispatchResearch(ctx, project, p.ID, p.Revision, "early", time.Now()); !errors.Is(err, ErrResearchConflict) {
		t.Fatal(err)
	}
	fire, err := s.DispatchResearch(ctx, project, p.ID, 0, "", time.Now())
	requireP0(t, err)
	if fire.ID != 0 {
		t.Fatal(fire)
	}
	receipts := m2Receipts(t, ctx, s, exp, []string{"https://example.org/p1"})
	v := m2SubmitAccept(t, ctx, s, project, exp, m2Snapshot(1, 1, receipts, nil))
	due, err := s.DueResearchPlans(ctx, time.Now().Add(24*time.Hour))
	requireP0(t, err)
	d, err := s.ResearchDashboard(ctx, project, 0)
	requireP0(t, err)
	if len(due) > 0 || len(d.Fires) > 0 || !d.Plans[2].WaitingForBaseline {
		t.Fatal(due, d)
	}
	before := time.Now().UTC().Truncate(time.Microsecond)
	_, err = s.ConfirmResearchBaseline(ctx, project, series.ID, v.ID, nil, "tester", "")
	requireP0(t, err)
	after := time.Now().UTC()
	d, err = s.ResearchDashboard(ctx, project, 0)
	requireP0(t, err)
	if len(d.Fires) > 0 || d.Plans[0].Enabled || d.Plans[0].WaitingForBaseline {
		t.Fatal(d)
	}
	for _, plan := range d.Plans[1:] {
		delta := 6 * time.Hour
		if plan.ID == other.ID {
			delta = 2 * time.Hour
		}
		if !plan.Enabled || plan.WaitingForBaseline || plan.Next.Before(before.Add(delta)) || plan.Next.After(after.Add(delta)) || len(plan.Preview) != 3 {
			t.Fatal(plan)
		}
	}
	fire, err = s.DispatchResearch(ctx, project, other.ID, 0, "", d.Plans[1].Next)
	requireP0(t, err)
	if fire.Task == 0 {
		t.Fatal(fire)
	}
	_, err = s.DispatchResearch(ctx, project, other.ID, 0, "", d.Plans[1].Next)
	requireP0(t, err)
	d, err = s.ResearchDashboard(ctx, project, 0)
	requireP0(t, err)
	if len(d.Fires) != 1 {
		t.Fatal(d)
	}
}

func TestWaitingPlanUpgrade(t *testing.T) {
	ctx, s, active, _, dsn := m3Plan(t, m3Config())
	_, _, _, err := s.CreateResearch(ctx, ResearchStart{ProjectID: active.Project, Title: "existing series", Scope: m2Scope(1), Interval: &ResearchInterval{Unit: "days", Every: 1, At: "09:00"}, DraftTimezone: "Asia/Shanghai", Paused: true})
	requireP0(t, err)
	prior, err := s.ResearchDashboard(ctx, active.Project, 0)
	requireP0(t, err)
	if len(prior.Plans) != 2 || prior.Plans[0].Enabled {
		t.Fatal(prior)
	}
	// Recreate the v74 constraint with both active and disabled plans in place.
	_, err = s.pool.ExecContext(ctx, `BEGIN;
 ALTER TABLE public.research_plans ALTER COLUMN next_slot SET NOT NULL;
 DELETE FROM public.schema_migrations WHERE version>=75;
 COMMIT;`)
	requireP0(t, err)
	s.Close()
	upgraded, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	defer upgraded.Close()
	d, err := upgraded.ResearchDashboard(ctx, active.Project, 0)
	requireP0(t, err)
	if len(d.Plans) != 2 || len(d.Fires) != 0 {
		t.Fatal(d)
	}
	for i, p := range d.Plans {
		old := prior.Plans[i]
		if p.ID != old.ID || p.Revision != old.Revision || p.Enabled != old.Enabled || p.WaitingForBaseline || p.Enabled && !p.Next.Equal(old.Next) {
			t.Fatal(old, p)
		}
	}
	waiting, err := upgraded.SwitchResearchPlan(ctx, active.Project, d.Plans[0].ID, d.Plans[0].Revision, true, time.Now())
	requireP0(t, err)
	if !waiting.WaitingForBaseline || !waiting.Next.IsZero() {
		t.Fatal(waiting)
	}
}
