package runstore

import (
	"testing"
)

func TestWorkerHistoryKeepsArchivedResults(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	_, n := p0Claim(t, ctx, g)
	attempt := WithExecution(ctx, n.Revision, n.AttemptID)
	intent := n.ID
	requireP0(t, g.AppendActivity(attempt, &Activity{
		NodeID: &intent, Worker: n.Owner, Kind: "text", Summary: "drafting January", Detail: "collecting January inventory",
	}))
	requireP0(t, g.AppendActivity(attempt, &Activity{
		NodeID: &intent, Worker: n.Owner, Kind: "result", Summary: "January delivered", Detail: "January warehouse count is 42",
	}))
	requireP0(t, g.SetIntentState(attempt, n.ID, []string{"running"}, "done", "ok"))

	current, more, err := g.WorkerHistory(ctx, WorkerHistoryFilter{Scope: WorkerHistoryCurrent})
	requireP0(t, err)
	if more || len(current) != 1 || current[0].IntentID != n.ID || !current[0].Current || current[0].Output != "January warehouse count is 42" {
		t.Fatalf("current workers=%+v more=%v", current, more)
	}
	empty, _, err := g.WorkerHistory(ctx, WorkerHistoryFilter{})
	requireP0(t, err)
	if len(empty) != 0 {
		t.Fatalf("revision 1 should have no historical workers: %+v", empty)
	}

	next := "February inventory"
	_, err = s.ReviseExploration(ctx, e.ID, ExplorationEdit{Expected: e.Revision, Goal: &next})
	requireP0(t, err)
	nodes, err := g.ListNodes(ctx)
	requireP0(t, err)
	for _, node := range nodes {
		if node.Kind == NodeKindIntent {
			t.Fatalf("current graph still lists archived worker %d", node.ID)
		}
	}

	items, more, err := g.WorkerHistory(ctx, WorkerHistoryFilter{Query: "January warehouse"})
	requireP0(t, err)
	if more || len(items) != 1 {
		t.Fatalf("historical search=%+v more=%v", items, more)
	}
	got := items[0]
	if got.IntentID != n.ID || got.Revision != 1 || got.Current || got.State != StateIntentDone || got.Output != "January warehouse count is 42" || got.Steps < 2 {
		t.Fatalf("archived worker=%+v", got)
	}
	miss, _, err := g.WorkerHistory(ctx, WorkerHistoryFilter{Query: "February"})
	requireP0(t, err)
	if len(miss) != 0 {
		t.Fatalf("unexpected historical match: %+v", miss)
	}

	_, second := p0Claim(t, ctx, g)
	page, more, err := g.WorkerHistory(ctx, WorkerHistoryFilter{Scope: WorkerHistoryAll, Limit: 1})
	requireP0(t, err)
	if !more || len(page) != 1 || page[0].IntentID != second.ID || !page[0].Current {
		t.Fatalf("all-scope page=%+v more=%v", page, more)
	}
	older, more, err := g.WorkerHistory(ctx, WorkerHistoryFilter{Scope: WorkerHistoryAll, Before: page[0].IntentID, Limit: 1})
	requireP0(t, err)
	if more || len(older) != 1 || older[0].IntentID != n.ID || older[0].Current {
		t.Fatalf("older page=%+v more=%v", older, more)
	}
}
