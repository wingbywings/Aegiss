package runstore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func TestPauseReportScopeAndLateEvidence(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	invalidations := 0
	s.SetPauseNotifier(func(task int64) {
		if task != e.ID {
			t.Fatal(task)
		}
		invalidations++
	})
	report := func(key string, offset int) map[string]any {
		t.Helper()
		data, err := g.PauseReport(ctx, e.ProjectID, key, offset)
		requireP0(t, err)
		var out map[string]any
		requireP0(t, json.Unmarshal(data, &out))
		if strings.Contains(string(data), "PRIVATE") {
			t.Fatal("raw input in snapshot")
		}
		return out
	}
	if r := report("", 0); r["state"] != "none" {
		t.Fatal(r)
	}
	_, peer := p0Claim(t, ctx, g)
	_, root := p0Claim(t, ctx, g)
	c := WithExecution(ctx, e.Revision, root.AttemptID)
	var first int64
	for i := 0; i < 22; i++ {
		id, err := g.BeginReceipt(c, root.ID, "Write")
		requireP0(t, err)
		if i == 0 {
			first = id
		}
	}
	requireP0(t, g.SetIntentStateWithCause(c, root.ID, []string{"running"}, "stopped", "", "planner_kill"))
	key, err := g.ActivePauseID(ctx, e.Revision)
	requireP0(t, err)
	if r := report("", 0); r["state"] != "pending" || r["total"] != float64(22) {
		t.Fatal(r)
	}
	render := func(_ []ClassifiedUncertainReceipt, _ []int64) Activity {
		return Activity{Kind: "result", Tool: "uncertain-operation-pause", Detail: "PRIVATE"}
	}
	a, err := g.AppendInterruptNotice(ctx, e.Revision, 0, false, render)
	requireP0(t, err)
	if a == nil {
		t.Fatal("no notice")
	}
	requireP0(t, g.SetIntentStateWithCause(WithCascadePause(WithExecution(ctx, e.Revision, peer.AttemptID), key), peer.ID, []string{"running"}, "open", "", "cascade_pause"))
	r := report("", 0)
	if r["state"] != "ready" || r["incident"] != key || r["root_attempt"] != float64(root.AttemptID) || len(r["attempts"].([]any)) != 2 || len(r["items"].([]any)) != 20 || len(report("", 20)["items"].([]any)) != 2 {
		t.Fatal(r)
	}
	if _, err = g.PauseReport(ctx, e.ProjectID+1, key, 0); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("wrong project", err)
	}
	other, err := s.CreateExploration(ctx, e.ProjectID, nil, "", "other", 1, 0)
	requireP0(t, err)
	if _, err = s.ExplorationGraph(other.ID).PauseReport(ctx, e.ProjectID, key, 0); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("wrong task", err)
	}
	requireP0(t, g.SavePauseResources(ctx, key, []PauseResource{{At: time.Now(), State: "exited", Container: "deadbeef1234", OOM: true}}))
	data, err := s.PlannerSideStatus(ctx, e.ID)
	requireP0(t, err)
	if strings.Contains(data, "deadbeef1234") || strings.Contains(data, "PRIVATE") || !strings.Contains(data, key) || !strings.Contains(data, "cascade_pause") {
		t.Fatal(data)
	}
	requireP0(t, s.SetExplorationStatus(ctx, e.ID, "open", ""))
	if r = report("", 0); r["state"] != "none" || r["total"] != float64(0) {
		t.Fatal(r)
	}
	_, next := p0Claim(t, ctx, g)
	c2 := WithExecution(ctx, e.Revision, next.AttemptID)
	_, err = g.BeginReceipt(c2, next.ID, "kalshi_trade")
	requireP0(t, err)
	requireP0(t, g.SetIntentStateWithCause(c2, next.ID, []string{"running"}, "exhausted", "", "worker_timeout"))
	_, err = g.AppendInterruptNotice(ctx, e.Revision, 0, false, render)
	requireP0(t, err)
	before := invalidations
	code := -1
	err = g.FinishObservedReceipt(c, first, "unknown", toolreceipt.Result{ExitCode: &code, Target: "PRIVATE"}, &ReceiptObservation{ReturnedAt: time.Now().Add(2 * time.Second), Provisional: "failed"})
	if !errors.Is(err, ErrAegissStale) || invalidations != before+1 {
		t.Fatal(err, invalidations)
	}
	requireP0(t, g.ReviewInterrupt(ctx, e.Revision, first, false))
	if invalidations != before+2 {
		t.Fatal("review did not invalidate")
	}
	if r = report("", 0); r["total"] != float64(1) || r["cause"] != "worker_timeout" || r["incident"] == key {
		t.Fatal(r)
	}
	old := report(key, 0)
	entry := old["items"].([]any)[0].(map[string]any)
	if entry["state"] != "unknown" || entry["exit_code"] != float64(-1) || entry["late_ms"] == nil || old["unreviewed"] != float64(21) || old["resumed_at"] == nil {
		t.Fatal(entry)
	}
}

func TestPauseMetricsUnits(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	metrics := func(from, until time.Time) map[string]any {
		t.Helper()
		b, err := s.PauseMetrics(ctx, e.ProjectID, 0, from, until)
		requireP0(t, err)
		var out map[string]any
		requireP0(t, json.Unmarshal(b, &out))
		return out
	}
	now := time.Now()
	if empty := metrics(now.Add(-time.Hour), now); empty["pauses_per_100"] != nil || empty["unknown_percent"] != nil || empty["terminated_unknown_percent"] != nil {
		t.Fatal(empty)
	}
	requireP0(t, g.RecordControl(ctx, now, "planner", "kill", 123, 0, "", false))
	for i := 0; i < 2; i++ {
		_, n := p0Claim(t, ctx, g)
		c := WithExecution(ctx, e.Revision, n.AttemptID)
		requireP0(t, g.RecordControl(ctx, time.Now(), "planner", "kill", n.ID, n.AttemptID, "", true))
		if i > 0 {
			for range 2 {
				_, err := g.BeginReceipt(c, n.ID, "Write")
				requireP0(t, err)
			}
		}
		requireP0(t, g.SetIntentStateWithCause(c, n.ID, []string{"running"}, "stopped", "", "planner_kill"))
	}
	m := metrics(now.Add(-time.Minute), now.Add(time.Minute))
	for name, want := range map[string]float64{"pauses": 1, "attempts": 2, "unknown": 2, "settled": 2, "terminated": 2, "terminated_unknown": 1, "terminated_unknown_percent": 50, "pauses_per_100": 50} {
		if m[name] != want {
			t.Fatalf("%s: %v", name, m)
		}
	}
	req := m["requests"].([]any)[0].(map[string]any)
	if req["requested"] != float64(3) || req["accepted"] != float64(2) || req["pauses"] != float64(1) {
		t.Fatal(req)
	}
}

func TestPauseControlAttribution(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	_, n := p0Claim(t, ctx, g)
	c := WithExecution(ctx, e.Revision, n.AttemptID)
	_, err := g.BeginReceipt(c, n.ID, "Write")
	requireP0(t, err)
	now := time.Now()
	requireP0(t, g.RecordControl(ctx, now, "operator", "kill", n.ID, n.AttemptID, "", true))
	requireP0(t, g.RecordControl(ctx, now, "planner", "kill", n.ID, n.AttemptID, "", true))
	requireP0(t, g.RecordControl(ctx, now.Add(time.Millisecond), "operator", "kill", n.ID, n.AttemptID, "duplicate", true))
	requireP0(t, g.SetIntentStateWithCause(c, n.ID, []string{"running"}, "stopped", "", "operator_kill"))
	b, err := s.PauseMetrics(ctx, e.ProjectID, e.ID, now.Add(-time.Minute), now.Add(time.Minute))
	requireP0(t, err)
	var m struct {
		Terminated int
		Requests   []struct {
			Actor, Reason      string
			Terminated, Pauses int
		}
	}
	requireP0(t, json.Unmarshal(b, &m))
	if m.Terminated != 0 || len(m.Requests) != 3 {
		t.Fatal(m)
	}
	for _, row := range m.Requests {
		want := 0
		if row.Actor == "operator" && row.Reason == "" {
			want = 1
		}
		if row.Terminated != want || row.Pauses != want {
			t.Fatal(m)
		}
	}
}

func TestPauseReportApprovalOnlyAndRecovery(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	_, n := p0Claim(t, ctx, g)
	_, err := s.pool.ExecContext(ctx, `INSERT INTO public.approval_requests(project_id,exploration_id,intent_id,tool) VALUES ($1,$2,$3,'Write')`, e.ProjectID, e.ID, n.ID)
	requireP0(t, err)
	for range 2 {
		_, err = g.ResetRunningIntents(ctx)
		requireP0(t, err)
	}
	render := func(rs []ClassifiedUncertainReceipt, approvals []int64) Activity {
		if len(rs) != 0 || len(approvals) != 1 {
			t.Fatalf("got %v %v", rs, approvals)
		}
		return Activity{Kind: "result", Tool: "uncertain-operation-pause"}
	}
	a, err := g.AppendInterruptNotice(ctx, e.Revision, 0, false, render)
	requireP0(t, err)
	if a == nil {
		t.Fatal("missing notice")
	}
	again, err := g.AppendInterruptNotice(ctx, e.Revision, 0, false, render)
	requireP0(t, err)
	if again != nil {
		t.Fatal("duplicate notice")
	}
	b, err := g.PauseReport(ctx, e.ProjectID, "", 0)
	requireP0(t, err)
	var report struct {
		Cause                 string
		Approvals, Unreviewed int
		Items                 []json.RawMessage
	}
	requireP0(t, json.Unmarshal(b, &report))
	if report.Cause != "approval" || report.Approvals != 1 || report.Unreviewed != 0 || len(report.Items) != 1 {
		t.Fatal(string(b))
	}
}

func TestPauseReportConcurrentRoot(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	_, one := p0Claim(t, ctx, g)
	_, two := p0Claim(t, ctx, g)
	for _, n := range []*ExplorationNode{one, two} {
		c := WithExecution(ctx, e.Revision, n.AttemptID)
		ok, err := g.BeginReceipt(c, n.ID, "Write")
		requireP0(t, err)
		requireP0(t, g.FinishReceipt(c, ok, "ok", toolreceipt.Result{Target: "PRIVATE"}))
		_, err = g.BeginReceipt(c, n.ID, "kalshi_trade")
		requireP0(t, err)
	}
	errs := make(chan error, 2)
	for _, n := range []*ExplorationNode{one, two} {
		go func() {
			c := WithExecution(ctx, e.Revision, n.AttemptID)
			errs <- g.SetIntentStateWithCause(c, n.ID, []string{"running"}, "exhausted", "", "worker_timeout")
		}()
	}
	for range 2 {
		requireP0(t, <-errs)
	}
	var grouped, affected int
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT count(DISTINCT i.pause_id),count(DISTINCT a.id)
 FROM public.exploration_interrupts i JOIN public.exploration_attempts a ON a.pause_id=i.pause_id
 WHERE i.exploration_id=$1`, e.ID).Scan(&grouped, &affected))
	if grouped != 1 || affected != 2 {
		t.Fatal(grouped, affected)
	}
	b, err := g.PauseReport(ctx, e.ProjectID, "", 0)
	requireP0(t, err)
	var r struct{ Total, Confirmed, Unreviewed int }
	requireP0(t, json.Unmarshal(b, &r))
	if r.Total != 2 || r.Confirmed != 2 || r.Unreviewed != 2 || strings.Contains(string(b), "PRIVATE") {
		t.Fatal(string(b))
	}
}
