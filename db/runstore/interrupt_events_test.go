package runstore

import (
	"fmt"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
	"sync"
	"testing"
)

func TestInterruptEventRecoveryAndConcurrency(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	makeEvent := func(cmd string) (int64, int64) {
		_, n := p0Claim(t, ctx, g)
		recordBashCommand(t, g, n, cmd)
		c := WithExecution(ctx, n.Revision, n.AttemptID)
		rid, err := g.BeginBashReceipt(c, n.ID, cmd)
		requireP0(t, err)
		requireP0(t, g.FinishReceipt(c, rid, "unknown", toolreceipt.Result{}))
		requireP0(t, g.SetIntentState(c, n.ID, []string{"running"}, "exhausted", "timeout"))
		return n.AttemptID, rid
	}
	a, id := makeEvent("ls")
	b, id2 := makeEvent("grep OK file.log")
	render := func(items []ClassifiedUncertainReceipt, _ []int64) Activity {
		if len(items) != 1 || items[0].State != "unknown" {
			t.Errorf("bad items: %v", items)
		}
		return Activity{Worker: "planner", Kind: "result", Tool: "inspectable-interrupt", Detail: fmt.Sprint(items[0].ID)}
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			act, err := g.AppendInterruptNotice(ctx, e.Revision, a, true, render)
			if err != nil || act != nil && act.Detail != fmt.Sprint(id) {
				t.Errorf("publish: %v %v", act, err)
			}
		})
	}
	wg.Wait()
	for range 24 {
		requireP0(t, g.AppendActivity(ctx, &Activity{Worker: "planner", Kind: "round"}))
	}
	act, err := g.AppendInterruptNotice(ctx, e.Revision, a, true, render)
	requireP0(t, err)
	if act != nil {
		t.Fatal("repeated after window")
	}
	act, err = s.ExplorationGraph(e.ID).AppendInterruptNotice(ctx, e.Revision, 0, true, render)
	requireP0(t, err)
	if act == nil || act.Detail != fmt.Sprint(id2) {
		t.Fatal("pending second notice lost", b)
	}
	var count int
	requireP0(t, s.pool.QueryRowContext(ctx, "SELECT count(*) FROM public.task_activities WHERE exploration_id=$1 AND tool='inspectable-interrupt'", e.ID).Scan(&count))
	if count != 2 {
		t.Fatal(count)
	}
	_, n := p0Claim(t, ctx, g)
	recordBashCommand(t, g, n, "ls")
	c := WithExecution(ctx, n.Revision, n.AttemptID)
	bad, err := g.BeginBashReceipt(c, n.ID, "python3 write.py")
	requireP0(t, err)
	_, err = g.ResetRunningIntents(ctx)
	requireP0(t, err)
	exp, err := s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if exp.Status != "paused" {
		t.Fatal("misclassified by nearest command")
	}
	act, err = g.AppendInterruptNotice(ctx, e.Revision, 0, false, render)
	requireP0(t, err)
	if act == nil || act.Detail != fmt.Sprint(bad) {
		t.Fatal("unsafe notice lost")
	}
	requireP0(t, s.SetExplorationStatus(ctx, e.ID, "open", ""))
	var state, resolution string
	var resumed, reviewed bool
	requireP0(t, s.pool.QueryRowContext(ctx, "SELECT r.state,i.resolution,i.resumed_at IS NOT NULL,i.resolved_at IS NOT NULL FROM public.exploration_interrupts i JOIN public.execution_receipts r ON r.id=i.event_id WHERE i.event_id=$1", bad).Scan(&state, &resolution, &resumed, &reviewed))
	if state != "unknown" || resolution != "" || !resumed || reviewed {
		t.Fatal(state, resolution)
	}
}
