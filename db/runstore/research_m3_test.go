package runstore

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/objective"
)

func m3Config() ResearchPlanConfig {
	return ResearchPlanConfig{Template: ResearchTemplateGeneral, Baseline: "latest", Approval: "manual", Instructions: "recheck findings",
		Schedule: objective.Schedule{Timezone: "UTC", At: "09:00", Weekdays: []int{1}, WindowMinutes: 60, Misfire: "latest"},
		Limits:   ResearchLimits{Calls: 3, Tokens: 10000, Workers: 2, Concurrent: 1, Minutes: 60}}
}
func m3Plan(t *testing.T, config ResearchPlanConfig) (context.Context, *AegissStore, ResearchPlan, int64, string) {
	t.Helper()
	ctx, s, project, dsn := m2Store(t)
	series, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "M3", Scope: m2Scope(1)})
	requireP0(t, err)
	receipts := m2Receipts(t, ctx, s, exp, []string{"https://example.org/p1"})
	v := m2SubmitAccept(t, ctx, s, project, exp, m2Snapshot(1, 1, receipts, nil))
	_, err = s.ConfirmResearchBaseline(ctx, project, series.ID, v.ID, nil, "tester", "V1")
	requireP0(t, err)
	now := time.Now().UTC()
	draft, err := s.SaveResearchPlan(ctx, ResearchPlan{Project: project, Series: series.ID, Config: config}, now)
	requireP0(t, err)
	if draft.Enabled || len(draft.Preview) != 3 {
		t.Fatal(draft)
	}
	p, err := s.SwitchResearchPlan(ctx, project, draft.ID, draft.Revision, true, now)
	requireP0(t, err)
	return ctx, s, p, v.ID, dsn
}
func TestM3DSTPreview(t *testing.T) {
	c := m3Config()
	c.Schedule.Timezone = "America/New_York"
	c.Schedule.Weekdays = []int{7}
	c.Schedule.At = "02:30"
	slots, err := c.Preview(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	requireP0(t, err)
	if slots[0].Day() != 1 || slots[1].Day() != 15 || slots[1].Hour() != 6 || slots[2].Day() != 22 {
		t.Fatal(slots)
	}
	c.Schedule.At = "01:30"
	slots, err = c.Preview(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	requireP0(t, err)
	if slots[0].Day() != 1 || slots[1].Day() != 8 || slots[2].Day() != 15 {
		t.Fatal(slots)
	}
	c.Schedule.Timezone = "invalid"
	if _, err = c.Preview(time.Now()); err == nil {
		t.Fatal("invalid timezone")
	}
}
func TestM3ConcurrentSlots(t *testing.T) {
	ctx, s, p, v, _ := m3Plan(t, m3Config())
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := s.DispatchResearch(ctx, p.Project, p.ID, 0, "", p.Next); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	dashboard, err := s.ResearchDashboard(ctx, p.Project, 0)
	requireP0(t, err)
	if len(dashboard.Fires) != 1 {
		t.Fatal(len(dashboard.Fires))
	}
	var f ResearchFire
	requireP0(t, json.Unmarshal(dashboard.Fires[0], &f))
	if f.Task == 0 {
		t.Fatal(f)
	}
	period, err := s.ResearchPeriodByTask(ctx, p.Project, f.Task)
	requireP0(t, err)
	if *period.SourceVersionID != v || period.FrozenDigest == "" || period.PeriodNo != 2 {
		t.Fatal(period)
	}
	// Simulate an outage spanning multiple slots with the first task still active.
	at := p.Next.Add(21*24*time.Hour + 3*time.Hour)
	wait, err := s.DispatchResearch(ctx, p.Project, p.ID, 0, "", at)
	requireP0(t, err)
	if wait.State != "waiting" || wait.Reason != "prior_active" {
		t.Fatal(wait)
	}
	requireP0(t, s.SetExplorationStatus(ctx, f.Task, "cancelled", "done"))
	next, err := s.DispatchResearch(ctx, p.Project, p.ID, 0, "", at)
	requireP0(t, err)
	if next.ID != wait.ID || next.Task == 0 || next.Task == f.Task {
		t.Fatal(next)
	}
	dashboard, err = s.ResearchDashboard(ctx, p.Project, 0)
	requireP0(t, err)
	if len(dashboard.Fires) != 4 {
		t.Fatal(len(dashboard.Fires))
	}
	for _, item := range dashboard.Fires[1:3] {
		var row ResearchFire
		requireP0(t, json.Unmarshal(item, &row))
		if row.State != "merged" {
			t.Fatal(row)
		}
	}
	_, err = s.SwitchResearchPlan(ctx, p.Project, p.ID, p.Revision, false, at)
	requireP0(t, err)
	cur, err := s.GetExploration(ctx, next.Task)
	requireP0(t, err)
	if cur.Status != "open" {
		t.Fatal("pausing schedule interrupted work")
	}
	none, err := s.DispatchResearch(ctx, p.Project, p.ID, 0, "", at.Add(8*24*time.Hour))
	requireP0(t, err)
	if none.ID != 0 {
		t.Fatal(none)
	}
}
func TestM3TrialsAndWithdraw(t *testing.T) {
	c := m3Config()
	c.Schedule.Misfire = "skip"
	c.Approval = "review"
	ctx, s, p, v, _ := m3Plan(t, c)
	_, err := s.DispatchResearch(ctx, p.Project, p.ID, 0, "", p.Next.Add(61*time.Minute))
	requireP0(t, err)
	now := time.Now()
	first, err := s.DispatchResearch(ctx, p.Project, p.ID, p.Revision, "one", now)
	requireP0(t, err)
	again, err := s.DispatchResearch(ctx, p.Project, p.ID, p.Revision, "one", now)
	requireP0(t, err)
	if first.Task == 0 || again.Task != first.Task || first.ID != again.ID {
		t.Fatal(first, again)
	}
	other, err := s.SaveResearchPlan(ctx, ResearchPlan{Project: p.Project, Series: p.Series, Config: c}, now)
	requireP0(t, err)
	limited, err := s.DispatchResearch(ctx, p.Project, other.ID, other.Revision, "one", now)
	requireP0(t, err)
	if limited.Reason != "project_limit" {
		t.Fatal(limited)
	}
	g := s.ExplorationGraph(first.Task)
	nodes, err := g.ListNodes(ctx)
	requireP0(t, err)
	if !conditions(nodes[len(nodes)-1]).Acceptance.Review {
		t.Fatal("review missing")
	}
	_, err = s.pool.ExecContext(ctx, `UPDATE public.research_versions SET withdrawn_at=now() WHERE id=$1`, v)
	requireP0(t, err)
	_, _, err = s.PrepareResearchRun(ctx, first.Task)
	requireP0(t, err)
	exp, err := s.GetExploration(ctx, first.Task)
	requireP0(t, err)
	if exp.Status != "paused" {
		t.Fatal(exp)
	}
	requireP0(t, s.SetExplorationStatus(ctx, first.Task, "cancelled", "withdrawn"))
	f, err := s.DispatchResearch(ctx, p.Project, p.ID, p.Revision, "two", now)
	requireP0(t, err)
	if f.Task != 0 || f.Reason != "source_unavailable" {
		t.Fatal(f)
	}
	dashboard, err := s.ResearchDashboard(ctx, p.Project, 0)
	requireP0(t, err)
	if len(dashboard.Inbox) != 2 || len(dashboard.Fires) != 4 {
		t.Fatal(dashboard)
	}
	var firstSlot ResearchFire
	requireP0(t, json.Unmarshal(dashboard.Fires[3], &firstSlot))
	if firstSlot.Reason != "window_closed" {
		t.Fatal(firstSlot)
	}
}
func TestM3BudgetRace(t *testing.T) {
	ctx, s, p, _, _ := m3Plan(t, m3Config())
	f, err := s.DispatchResearch(ctx, p.Project, p.ID, p.Revision, "budget", time.Now())
	requireP0(t, err)
	price := ModelPricing{Priced: true, Input: 1, Output: 2}
	reserve := func(final bool) (int64, error) {
		return s.ReserveResearchCall(ctx, f.Task, "local", price, 4000, 1000, final)
	}
	a, err := reserve(false)
	requireP0(t, err)
	if _, err = reserve(false); !errors.Is(err, ErrPeriodLimit) {
		t.Fatal("inflight reservation omitted", err)
	}
	requireP0(t, s.SettleResearchCall(ctx, a, 20, 30))
	var wg sync.WaitGroup
	ids := make(chan int64, 12)
	for range 12 {
		wg.Go(func() {
			id, e := reserve(false)
			if e == nil {
				ids <- id
			} else if !errors.Is(e, ErrPeriodLimit) {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	close(ids)
	if len(ids) != 1 {
		t.Fatal(len(ids))
	}
	requireP0(t, s.SettleResearchCall(ctx, <-ids, 40, 10))
	final, err := reserve(true)
	requireP0(t, err)
	if _, err = reserve(true); !errors.Is(err, ErrPeriodLimit) {
		t.Fatal(err)
	}
	_, _, err = s.PrepareResearchRun(ctx, f.Task)
	requireP0(t, err)
	if err = s.SettleResearchCall(ctx, final, 1, 1); err == nil {
		t.Fatal("crashed call reused")
	}
	var n, tokens, cost int64
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT count(*),sum(input_tokens+output_tokens),sum(cost_micros) FROM public.research_call_charges WHERE fire_id=$1`, f.ID).Scan(&n, &tokens, &cost))
	if n != 3 || tokens != 5100 || cost != 6140 {
		t.Fatal(n, tokens, cost)
	}
}
func TestM3UnknownPriceAndInbox(t *testing.T) {
	c := m3Config()
	c.Limits.Micros = 100
	ctx, s, p, _, _ := m3Plan(t, c)
	f, err := s.DispatchResearch(ctx, p.Project, p.ID, p.Revision, "price", time.Now())
	requireP0(t, err)
	_, err = s.ReserveResearchCall(ctx, f.Task, "expensive", ModelPricing{Priced: true, Input: 2, Output: 3}, 40, 10, false)
	if !errors.Is(err, ErrPeriodLimit) {
		t.Fatal(err)
	}
	_, err = s.ReserveResearchCall(ctx, f.Task, "unknown", ModelPricing{}, 10, 10, false)
	if !errors.Is(err, ErrMissingPrice) {
		t.Fatal(err)
	}
	e, err := s.GetExploration(ctx, f.Task)
	requireP0(t, err)
	if e.Status != "paused" {
		t.Fatal(e)
	}
	d, err := s.ResearchDashboard(ctx, p.Project, 0)
	requireP0(t, err)
	if d.Unread != 2 || len(d.Inbox) != 2 {
		t.Fatal(d)
	}
	var item struct{ ID int64 }
	requireP0(t, json.Unmarshal(d.Inbox[0], &item))
	if s.ReadResearchNotice(ctx, p.Project+1, item.ID) == nil {
		t.Fatal("cross project read")
	}
	requireP0(t, s.ReadResearchNotice(ctx, p.Project, item.ID))
	d, err = s.ResearchDashboard(ctx, p.Project, 0)
	requireP0(t, err)
	if d.Unread != 1 {
		t.Fatal(d.Unread)
	}
}
func TestM3ApprovalRecovery(t *testing.T) {
	ctx, s, p, _, _ := m3Plan(t, m3Config())
	f, err := s.DispatchResearch(ctx, p.Project, p.ID, p.Revision, "approval", time.Now())
	requireP0(t, err)
	g := s.ExplorationGraph(f.Task)
	_, n := p0Claim(t, ctx, g)
	_, err = s.pool.ExecContext(ctx, `INSERT INTO public.approval_requests(project_id,exploration_id,intent_id,tool) VALUES($1,$2,$3,'Bash')`, p.Project, f.Task, n.ID)
	requireP0(t, err)
	for range 2 {
		_, _, err = s.PrepareResearchRun(ctx, f.Task)
		requireP0(t, err)
		_, err = g.ResetRunningIntents(ctx)
		requireP0(t, err)
	}
	d, err := s.ResearchDashboard(ctx, p.Project, 0)
	requireP0(t, err)
	e, err := s.GetExploration(ctx, f.Task)
	requireP0(t, err)
	if d.Unread != 1 || e.Status != "paused" {
		t.Fatal(e, d.Unread)
	}
	_, err = s.pool.ExecContext(ctx, `UPDATE public.approval_requests SET status='denied' WHERE exploration_id=$1`, f.Task)
	requireP0(t, err)
	d, err = s.ResearchDashboard(ctx, p.Project, 0)
	requireP0(t, err)
	if d.Unread != 0 {
		t.Fatal(d)
	}
}

func TestM3OutcomesAndRestore(t *testing.T) {
	ctx, s, p, v, dsn := m3Plan(t, m3Config())
	for i, want := range []string{"summary", "change"} {
		f, err := s.DispatchResearch(ctx, p.Project, p.ID, p.Revision, want, time.Now())
		requireP0(t, err)
		e, err := s.GetExploration(ctx, f.Task)
		requireP0(t, err)
		receipts := m2Receipts(t, ctx, s, e, []string{"https://example.org/p1"})
		g := s.ExplorationGraph(e.ID)
		goal, claim := p0Claim(t, ctx, g)
		use := WithExecution(ctx, claim.Revision, claim.AttemptID)
		fact, err := g.RecordWorkerFact(use, claim.ID, claim.Owner, map[string]any{"evidence": "new check"})
		requireP0(t, err)
		requireP0(t, g.SetIntentState(use, claim.ID, []string{"running"}, "done", ""))
		nodes, err := g.ListNodes(ctx)
		requireP0(t, err)
		for _, n := range nodes {
			if n.Kind == "goal" {
				requireP0(t, g.ProveGoal(ctx, n.ID, []int64{fact}, "verified"))
			}
		}
		if goal == 0 || s.SetExplorationStatus(ctx, e.ID, "achieved", "premature") == nil {
			t.Fatal("missing structured result")
		}
		snap := m2Snapshot(i+2, 1, receipts, nil)
		if i == 0 {
			// A period number in the generated headline counts as a change.
			snap.Headline = m2Snapshot(1, 1, nil, nil).Headline
		} else {
			snap.Headline = "Updated period finding"
			snap.Records = []map[string]any{{"pair_key": "BTC|48000", "price": 20}}
		}
		raw, _ := json.Marshal(snap)
		other, _, err := s.SubmitResearch(ctx, p.Project, e.ID, raw)
		requireP0(t, err)
		result, val, err := s.SubmitResearch(ctx, p.Project, e.ID, raw)
		requireP0(t, err)
		if !val.OK {
			t.Fatal(val)
		}
		requireP0(t, s.SetExplorationStatus(ctx, e.ID, "achieved", "done"))
		if _, _, err = s.SubmitResearch(ctx, p.Project, e.ID, raw); !errors.Is(err, ErrResearchConflict) {
			t.Fatal("late result", err)
		}
		if _, err = s.AcceptResearchVersion(ctx, p.Project, other.ID); !errors.Is(err, ErrResearchConflict) {
			t.Fatal("unsealed result", err)
		}
		_, err = s.AcceptResearchVersion(ctx, p.Project, result.ID)
		requireP0(t, err)
		var category string
		requireP0(t, s.pool.QueryRowContext(ctx, `SELECT i.category FROM public.research_inbox i JOIN public.research_fires f ON f.id=i.fire_id WHERE f.id=$1 AND f.result_version_id=$2`, f.ID, result.ID).Scan(&category))
		if category != want {
			t.Fatal(category)
		}
		cur, err := s.ResearchSeries(ctx, p.Project, p.Series)
		requireP0(t, err)
		if *cur.BaselineVersionID != v {
			t.Fatal("automatic baseline update")
		}
	}
	f, err := s.DispatchResearch(ctx, p.Project, p.ID, p.Revision, "restore", time.Now())
	requireP0(t, err)
	_, err = s.ReserveResearchCall(ctx, f.Task, "model", ModelPricing{}, 5, 5, false)
	requireP0(t, err)
	_, target, _ := newAegissTestDatabase(t)
	err = ReadRecovery(ctx, dsn, p.Project, func(c RecoveryCatalog, read func(string, func([]byte) error) error) error {
		return RestoreRecovery(ctx, target, c, "m3", func(load func(string, []json.RawMessage) error) error {
			for _, table := range c.Tables {
				if err := read(table, func(row []byte) error { return load(table, []json.RawMessage{row}) }); err != nil {
					return err
				}
			}
			return nil
		}, func(BackupInventory) error { return nil })
	})
	requireP0(t, err)
	restored, err := OpenAegiss(ctx, target)
	requireP0(t, err)
	defer restored.Close()
	dashboard, err := restored.ResearchDashboard(ctx, p.Project, 0)
	requireP0(t, err)
	if len(dashboard.Plans) != 1 || dashboard.Plans[0].Enabled || len(dashboard.Inbox) != 2 || dashboard.Unread != 1 || len(dashboard.Fires) != 3 {
		t.Fatal(dashboard)
	}
	cur, err := restored.GetExploration(ctx, f.Task)
	requireP0(t, err)
	if cur.Status != "paused" {
		t.Fatal("restored task autoran")
	}
}

func TestM3DeadlinesAndEdits(t *testing.T) {
	ctx, s, p, _, _ := m3Plan(t, m3Config())
	now := time.Now()
	f, err := s.DispatchResearch(ctx, p.Project, p.ID, p.Revision, "edits", now)
	requireP0(t, err)
	paused, err := s.SwitchResearchPlan(ctx, p.Project, p.ID, p.Revision, false, now)
	requireP0(t, err)
	exp, err := s.GetExploration(ctx, f.Task)
	requireP0(t, err)
	if exp.Status != "open" {
		t.Fatal("pause affected active task")
	}
	paused.Config.Limits.Workers = 4
	updated, err := s.SaveResearchPlan(ctx, paused, now)
	requireP0(t, err)
	if _, err = s.SwitchResearchPlan(ctx, p.Project, p.ID, paused.Revision, true, now); !errors.Is(err, ErrResearchConflict) {
		t.Fatal("stale preview", err)
	}
	if err = s.ResizeExploration(ctx, f.Task, 4); !errors.Is(err, ErrAegissStale) || !errors.Is(err, ErrPeriodWorkerLimit) {
		t.Fatal("worker cap", err)
	}
	if _, err = s.ReviseExploration(ctx, f.Task, ExplorationEdit{Workers: 3}); !errors.Is(err, ErrAegissStale) || !errors.Is(err, ErrPeriodWorkerLimit) {
		t.Fatal("edit worker cap", err)
	}
	requireP0(t, s.SetExplorationStatus(ctx, f.Task, "paused", ""))
	requireP0(t, s.SetExplorationStatus(ctx, f.Task, "open", ""))
	_, err = s.pool.ExecContext(ctx, `UPDATE public.research_fires SET deadline_unix=1 WHERE id=$1`, f.ID)
	requireP0(t, err)
	_, _, err = s.PrepareResearchRun(ctx, f.Task)
	requireP0(t, err)
	if err = s.SetExplorationStatus(ctx, f.Task, "open", ""); !errors.Is(err, ErrAegissStale) || !errors.Is(err, ErrPeriodExpired) {
		t.Fatal("expired resume", err)
	}
	requireP0(t, s.SetExplorationStatus(ctx, f.Task, "cancelled", ""))
	if _, err = s.RestartExploration(ctx, f.Task); !errors.Is(err, ErrAegissStale) || !errors.Is(err, ErrPeriodTerminal) {
		t.Fatal("expired restart", err)
	}
	if _, err = s.ReviseExploration(ctx, f.Task, ExplorationEdit{Restart: true}); !errors.Is(err, ErrAegissStale) || !errors.Is(err, ErrPeriodTerminal) {
		t.Fatal("expired revision", err)
	}
	next, err := s.DispatchResearch(ctx, p.Project, p.ID, updated.Revision, "new", now)
	requireP0(t, err)
	if next.Task == 0 || next.Task == f.Task {
		t.Fatal(next)
	}
	requireP0(t, s.ResizeExploration(ctx, next.Task, 4))
	d, err := s.ResearchDashboard(ctx, p.Project, 0)
	requireP0(t, err)
	if d.Unread != 1 {
		t.Fatal("timeout notices", d)
	}
}

func TestM3ZeroLimits(t *testing.T) {
	now := time.Now()
	cfg := m3Config()
	cfg.Limits.Calls = 0
	cfg.Limits.Tokens = 0
	cfg.Limits.Micros = 0
	cfg.Limits.Minutes = 0
	if _, err := cfg.Preview(now); err != nil {
		t.Fatalf("zero limits should be allowed: %v", err)
	}
	bad := cfg
	bad.Limits.Calls = 1
	if _, err := bad.Preview(now); err == nil {
		t.Fatal("calls=1 should be rejected")
	}
	bad = cfg
	bad.Limits.Tokens = 100
	if _, err := bad.Preview(now); err == nil {
		t.Fatal("tokens=100 should be rejected")
	}

	ctx, s, p, _, _ := m3Plan(t, cfg)
	f, err := s.DispatchResearch(ctx, p.Project, p.ID, p.Revision, "unlimited", now)
	requireP0(t, err)
	deadline, isResearch, err := s.PrepareResearchRun(ctx, f.Task)
	requireP0(t, err)
	if !isResearch || deadline != 0 {
		t.Fatalf("expected research run with no deadline, got deadline=%d isResearch=%v", deadline, isResearch)
	}
	exp, err := s.GetExploration(ctx, f.Task)
	requireP0(t, err)
	if exp.Status != "open" {
		t.Fatalf("zero-minute run should stay open, got %s", exp.Status)
	}
	for range 5 {
		id, err := s.ReserveResearchCall(ctx, f.Task, "glm", ModelPricing{}, 500000, 32768, false)
		requireP0(t, err)
		requireP0(t, s.SettleResearchCall(ctx, id, 100, 50))
	}
	requireP0(t, s.SetExplorationStatus(ctx, f.Task, "paused", ""))
	requireP0(t, s.SetExplorationStatus(ctx, f.Task, "open", ""))
}
