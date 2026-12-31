package runtimeapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/sidequestion"
)

type sideProbe struct {
	llm.Provider
	calls     []llm.CompletionRequest
	selection string
	stop      context.CancelFunc
}

func (p *sideProbe) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls = append(p.calls, req)
	if p.stop != nil {
		p.stop()
		return llm.Message{}, "", llm.Usage{}, ctx.Err()
	}
	m := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("reply")}}
	if len(req.Tools) > 0 {
		m.Content = []llm.ContentBlock{{Type: llm.BlockToolUse, Name: p.selection, Input: json.RawMessage(`{"query":"fresh"}`)}}
	}
	return m, "end_turn", llm.Usage{InputTokens: 5}, nil
}

func TestSideObservationIsolation(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	check(s.SetInitialPassword(ctx, []byte("fixture")))
	domain, err := s.CreateProject(ctx, "test", "test")
	check(err)
	exp, err := s.CreateExploration(ctx, domain.ID, nil, "", "goal", 1, 0)
	check(err)
	g := s.ExplorationGraph(exp.ID)
	id, err := g.AddNode(ctx, "intent", map[string]any{"summary": "probe"}, 0, "open", "planner")
	check(err)
	n, err := g.ClaimNextIntent(ctx, "worker")
	check(err)
	parent := sidequestion.Parent{TaskID: exp.ID, ExplorationID: exp.ID, IntentID: id}
	scope, err := s.ResolveSideScope(ctx, parent)
	check(err)
	model := sidequestion.Model{Model: "fake", WindowTokens: 32000}
	snap := sidequestion.Snapshot{Parent: scope.Parent, RunID: 1, Version: 1, CapturedAt: time.Now().UTC(), Model: model, Request: llm.CompletionRequest{
		Tools: []llm.ToolSchema{{Name: "Bash"}}, Messages: []llm.Message{llm.UserText("old execution marker"), {Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockThinking, Thinking: "hidden-thought"}, {Type: llm.BlockToolUse, Name: "Bash", ID: "one", Input: json.RawMessage(`{"command":"private-argument"}`)}}}, {Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("one", "paired-result", false)}}}}}
	check(s.SaveSideSnapshot(ctx, snap))
	check(g.AppendActivity(ctx, &db.Activity{NodeID: &id, AttemptID: n.AttemptID, Worker: "worker", Kind: "tool_result", Summary: "fresh-db-only-marker"}))
	_, err = s.CreateApprovalRequest(ctx, &db.ApprovalRequest{ProjectID: &domain.ID, ExplorationID: &exp.ID, IntentID: &id, Tool: "Write", Input: json.RawMessage(`{"path":"private-argument"}`), Reason: "test"})
	check(err)
	prov := &sideProbe{selection: "trace"}
	runner := agentrt.NewSideQuestionRunner(s, prov, model)
	ask := func(q string, o agentrt.SideOptions) *sidequestion.Exchange {
		t.Helper()
		ex, e := runner.AskScoped(ctx, parent, q, q, "zh", o, nil)
		check(e)
		return ex
	}
	state := func() string {
		t.Helper()
		attempts, e := g.Attempts(ctx, 0)
		check(e)
		receipts, e := g.Receipts(ctx, 0)
		check(e)
		activities, e := g.ListActivities(ctx, 0, 100)
		check(e)
		nodes, e := g.ListNodes(ctx)
		check(e)
		task, e := s.GetExploration(ctx, exp.ID)
		check(e)
		approvals, e := s.ListApprovalRequests(ctx, domain.ID, "", 100)
		check(e)
		raw, e := json.Marshal([]any{attempts, receipts, activities, nodes, task, approvals})
		check(e)
		return string(raw)
	}
	before := state()
	first := ask("first question", agentrt.SideOptions{})
	if len(prov.calls) != 1 || len(prov.calls[0].Tools) != 0 || prov.calls[0].Thinking != "disabled" || first.Context.ReportAsOf == "" || first.Context.AttemptID != n.AttemptID {
		t.Fatal(first)
	}
	raw, _ := json.Marshal(prov.calls[0])
	for _, v := range []string{"old execution marker", "fresh-db-only-marker", "paired-result"} {
		if !strings.Contains(string(raw), v) {
			t.Fatalf("missing %s", v)
		}
	}
	if strings.Contains(string(raw), "private-argument") || strings.Contains(string(raw), "hidden-thought") {
		t.Fatal("private data in prompt")
	}
	if ask("first question", agentrt.SideOptions{}).ID != first.ID || len(prov.calls) != 1 {
		t.Fatal("idempotent request issued twice")
	}
	auto := ask("inspect", agentrt.SideOptions{Inspect: true})
	if len(prov.calls) != 3 || auto.Usage.InputTokens != 10 || len(auto.Context.Sources) != 1 || auto.Context.Sources[0].Kind != "trace" || len(prov.calls[2].Tools) != 0 {
		t.Fatal(auto)
	}
	for _, tool := range prov.calls[1].Tools {
		if tool.Name == "Bash" {
			t.Fatal("inherited executor")
		}
	}
	prov.selection = "Bash"
	rejected := ask("bad selection", agentrt.SideOptions{Inspect: true})
	if !rejected.Context.LookupFailed || len(rejected.Context.Sources) != 0 {
		t.Fatal(rejected)
	}
	api := &aegissAPI{store: s}
	archive := httptest.NewRequest("POST", "/?archive=0", strings.NewReader(`{"question":"wrong scope"}`))
	archive.Header.Set("Content-Type", "application/json")
	archive.SetPathValue("id", fmt.Sprint(exp.ID))
	rejectedArchive := httptest.NewRecorder()
	api.askExplorationSideQuestion(rejectedArchive, archive)
	if rejectedArchive.Code != 400 || !strings.Contains(rejectedArchive.Body.String(), "side_archive_read_only") {
		t.Fatal(rejectedArchive.Body)
	}
	preview := func(body string, expected int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("id", fmt.Sprint(exp.ID))
		rr := httptest.NewRecorder()
		api.previewSideEvidence(rr, req)
		if rr.Code != expected || rr.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(rr.Code, rr.Body)
		}
		return rr.Body.String()
	}
	if !strings.Contains(preview(fmt.Sprintf(`{"intent_id":%d,"attempt_id":%d,"lookups":[{"kind":"trace"}]}`, id, n.AttemptID), 200), "fresh-db-only-marker") {
		t.Fatal("preview missing")
	}
	preview(fmt.Sprintf(`{"intent_id":%d,"attempt_id":%d}`, id, n.AttemptID+123), 404)
	preview(`{"role":"mainagent","lookups":[{"kind":"node","id":1}]}`, 400)
	preview(`{"role":"planner","lookups":[{"kind":"trace"}]}`, 400)
	preview(`{"role":"planner","lookups":[{"kind":"node","path":"file"}]}`, 400)
	preview(`{"role":"planner","revision":999}`, 409)
	if state() != before {
		t.Fatal("read changed execution state")
	}
	stored, err := s.SideSnapshot(ctx, scope.Key())
	check(err)
	if stored.Request.Tools[0].Name != "Bash" || stored.Version != 1 {
		t.Fatal("parent mutated")
	}
	check(g.SetIntentState(db.WithExecution(ctx, exp.Revision, n.AttemptID), id, []string{"running"}, "stopped", "test"))
	if !ask("stopped", agentrt.SideOptions{}).Context.Historical {
		t.Fatal("not historical")
	}
	check(g.SetIntentState(ctx, id, []string{"stopped"}, "open", ""))
	n2, err := g.ClaimNextIntent(ctx, "worker")
	check(err)
	second := ask("first question", agentrt.SideOptions{})
	raw, _ = json.Marshal(prov.calls[len(prov.calls)-1])
	if second.ID == first.ID || second.Context.AttemptID != n2.AttemptID || !second.Context.MissingSnapshot || strings.Contains(string(raw), "old execution marker") || strings.Contains(string(raw), "fresh-db-only-marker") || second.Context.RecentExchanges != 0 {
		t.Fatal(second)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	prov.stop = cancel
	interrupted, err := runner.Ask(cancelCtx, parent, "stop", "stop", nil)
	if err == nil || interrupted == nil || interrupted.Status != "cancelled" {
		t.Fatal(interrupted, err)
	}
	prov.stop = nil
	ask("after cancel", agentrt.SideOptions{})
}
