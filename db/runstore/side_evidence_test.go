package runstore

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
	"github.com/wingbywings/Aegiss/sidequestion"
)

func TestSideEvidenceScopeAndHistory(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	goal, n := p0Claim(t, ctx, g)
	run := WithExecution(ctx, n.Revision, n.AttemptID)
	p := sidequestion.Parent{ExplorationID: e.ID, IntentID: n.ID}
	scope, err := s.ResolveSideScope(ctx, p)
	requireP0(t, err)
	if scope.AttemptID != n.AttemptID || scope.Revision != n.Revision {
		t.Fatal(scope)
	}
	r, err := g.BeginReceipt(run, n.ID, "Write")
	requireP0(t, err)
	body := []byte("January confidential 结果")
	result := toolreceipt.Result{Target: "report.md"}
	result.Data(body)
	requireP0(t, g.FinishReceipt(run, r, "ok", result))
	f, err := g.RecordWorkerFact(run, n.ID, n.Owner, map[string]any{"summary": "observed", "receipt_ids": []int64{r}, "evidence": "measured", "confidence": "observed"})
	requireP0(t, err)
	_, err = s.pool.ExecContext(ctx, `INSERT INTO public.exploration_deliveries(exploration_id,revision,goal_id,fact_id,name,digest,content) VALUES ($1,1,$2,$3,'report.md',$4,$5)`, e.ID, goal, f, result.Digest, body)
	requireP0(t, err)
	var step int64
	for _, a := range []Activity{{Kind: "tool_use", Tool: "Write", Detail: "private-argument"}, {Kind: "thinking", Detail: "private-reasoning"}, {Kind: "tool_result", Detail: "fresh confidential", IsError: true}, {Kind: "text", Detail: "latest-output"}} {
		a.Worker = n.Owner
		a.NodeID = &n.ID
		a.AttemptID = n.AttemptID
		requireP0(t, g.AppendActivity(run, &a))
		if a.Kind == "tool_result" {
			step = a.ID
		}
	}
	_, err = s.CreateApprovalRequest(ctx, &ApprovalRequest{ProjectID: &e.ProjectID, ExplorationID: &e.ID, IntentID: &n.ID, Tool: "Write", Input: json.RawMessage(`{"secret":"private-input"}`), Reason: "check operation"})
	requireP0(t, err)
	redact := func(s string) string { return strings.ReplaceAll(s, "confidential", "***") }
	read := func(scope SideScope, q ...sidequestion.Source) string {
		t.Helper()
		report, err := s.ReadSideEvidence(ctx, scope, q, redact)
		requireP0(t, err)
		b, err := json.Marshal(report)
		requireP0(t, err)
		if strings.Contains(string(b), "private-") || strings.Contains(string(b), "confidential") {
			t.Fatal("unsafe projection", string(b))
		}
		return string(b)
	}
	got := read(scope, sidequestion.Source{Kind: "trace", Query: "fresh"}, sidequestion.Source{Kind: "facts", ID: f}, sidequestion.Source{Kind: "excerpt", ID: f})
	for _, str := range []string{"fresh ***", "latest-output", "measured", "check operation", "January *** 结果", "report.md", "last_error"} {
		if !strings.Contains(got, str) {
			t.Fatalf("missing %s: %s", str, got)
		}
	}
	got = read(scope, sidequestion.Source{Kind: "trace", ID: step}, sidequestion.Source{Kind: "receipts", ID: r}, sidequestion.Source{Kind: "artifacts"})
	if strings.Count(got, "report.md") < 4 {
		t.Fatal(got)
	}
	if _, err = s.ReadSideEvidence(ctx, scope, []sidequestion.Source{{Kind: "node", ID: goal}}, redact); !errors.Is(err, ErrSideLookup) {
		t.Fatal(err)
	}
	requireP0(t, g.SetIntentState(run, n.ID, []string{"running"}, "stopped", "superseded"))
	stopped, err := s.ResolveSideScope(ctx, p)
	requireP0(t, err)
	if !stopped.Historical || !strings.Contains(read(stopped), "superseded") {
		t.Fatal(stopped)
	}
	requireP0(t, g.SetIntentState(ctx, n.ID, []string{"stopped"}, "open", ""))
	queued, err := s.ResolveSideScope(ctx, p)
	requireP0(t, err)
	if queued.AttemptID != 0 || strings.Contains(read(queued), "fresh") {
		t.Fatal("queued leaked old attempt")
	}
	next, err := g.ClaimNextIntent(ctx, "work#1")
	requireP0(t, err)
	current, err := s.ResolveSideScope(ctx, p)
	requireP0(t, err)
	if current.Key() == scope.Key() || current.AttemptID != next.AttemptID {
		t.Fatal(current)
	}
	got = read(current, sidequestion.Source{Kind: "excerpt", ID: f}, sidequestion.Source{Kind: "trace", ID: step}, sidequestion.Source{Kind: "receipts", ID: r})
	for _, v := range []string{"fresh", "report.md", "check operation", "measured", "结果", "latest-output"} {
		if strings.Contains(got, v) {
			t.Fatal("old attempt leaked", got)
		}
	}
	previous, err := s.ResolveSideScope(ctx, scope.Parent)
	requireP0(t, err)
	if !previous.Historical || !strings.Contains(read(previous), "fresh") {
		t.Fatal(previous)
	}
	_, err = s.ResolveSideScope(ctx, queued.Parent)
	if !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	p.AttemptID = next.AttemptID + 1000
	if _, err = s.ResolveSideScope(ctx, p); !errors.Is(err, ErrSideParentGone) {
		t.Fatal(err)
	}
	planner, err := s.ResolveSideScope(ctx, sidequestion.Parent{ExplorationID: e.ID, Role: "planner"})
	requireP0(t, err)
	_, err = g.RecordProofGap(ctx, goal, "test", ProofGap{Code: "missing", Message: "needs proof"})
	requireP0(t, err)
	got = read(planner, sidequestion.Source{Kind: "node", ID: goal})
	if !strings.Contains(got, "needs proof") || !strings.Contains(got, "write January") {
		t.Fatal(got)
	}
	change := "February"
	_, err = s.ReviseExploration(ctx, e.ID, ExplorationEdit{Expected: e.Revision, Goal: &change})
	requireP0(t, err)
	if _, err = s.ReadSideEvidence(ctx, planner, nil, redact); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	history, err := s.ResolveSideScope(ctx, scope.Parent)
	requireP0(t, err)
	if !history.Historical || !strings.Contains(read(history), "fresh") {
		t.Fatal(history)
	}
}

func TestSideArchivesVersionedHistory(t *testing.T) {
	ctx, s, e := p0Task(t)
	old := sidequestion.Parent{TaskID: e.ID, ExplorationID: e.ID, Role: "planner"}
	current, err := s.ResolveSideScope(ctx, old)
	requireP0(t, err)
	for _, p := range []sidequestion.Parent{old, current.Parent} {
		snap := sidequestion.Snapshot{Parent: p}
		_, _, err := s.StartSideRequest(ctx, p, snap, "duplicate", "question")
		requireP0(t, err)
		requireP0(t, s.SaveSideMemory(ctx, p.Key(), sidequestion.Memory{History: "old answer"}))
	}
	goal := "new task revision"
	_, err = s.ReviseExploration(ctx, e.ID, ExplorationEdit{Expected: e.Revision, Goal: &goal})
	requireP0(t, err)
	next, err := s.ResolveSideScope(ctx, old)
	requireP0(t, err)
	list, err := s.SideArchives(ctx, next)
	requireP0(t, err)
	if len(list) != 2 || list[0] != e.Revision || list[1] != 0 {
		t.Fatal(list)
	}
	mem, err := s.SideMemory(ctx, next.Key())
	requireP0(t, err)
	if mem.History != "" || next.Key() == current.Key() {
		t.Fatal("inherited history")
	}
	role := old
	role.Role = "mainagent"
	main, err := s.ResolveSideScope(ctx, role)
	requireP0(t, err)
	list, err = s.SideArchives(ctx, main)
	requireP0(t, err)
	if len(list) != 0 {
		t.Fatal("planner history crossed roles")
	}
	role.Role = "invalid"
	if _, err := s.ResolveSideScope(ctx, role); !errors.Is(err, ErrSideParentGone) {
		t.Fatal("accepted unknown role")
	}
}
