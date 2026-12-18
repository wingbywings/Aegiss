package runstore

import (
	"errors"
	"fmt"
	"testing"
)

func TestLikeEscape(t *testing.T) {
	cases := [][2]string{
		{"plain", "plain"},
		{"100% done", `100\% done`},
		{"a_b_c", `a\_b\_c`},
		{`path\to\%_file`, `path\\to\\\%\_file`},
	}
	for _, tc := range cases {
		if got := likeEscape(tc[0]); got != tc[1] {
			t.Fatalf("likeEscape(%q) = %q, want %q", tc[0], got, tc[1])
		}
	}
}

func TestActivityPageAndSummary(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(err)
	defer s.Close()
	check(s.SetInitialPassword(ctx, []byte("test")))

	p, err := s.CreateProject(ctx, "page", "page-case")
	check(err)
	e, err := s.CreateExploration(ctx, p.ID, nil, "", "paginate", 1, 0)
	check(err)
	g := s.ExplorationGraph(e.ID)
	intentID, err := g.AddNode(ctx, "intent", map[string]any{"summary": "step"}, 0, "running", "planner")
	check(err)
	intent2ID, err := g.AddNode(ctx, "intent", map[string]any{"summary": "step2"}, 0, "running", "planner")
	check(err)

	rows := []Activity{
		{Worker: "human", Kind: "user", Summary: "hello"},
		{Worker: "mainagent", Kind: "model", Summary: "m-main-1"},
		{Worker: "mainagent", Kind: "usage", Summary: "u-main", InputTokens: intPtr(10), OutputTokens: intPtr(5)},
		{Worker: "mainagent", Kind: "result", Summary: "main-r1", InputTokens: intPtr(100), OutputTokens: intPtr(20)},
		{Worker: "planner", Kind: "model", Summary: "m-plan-1"},
		{Worker: "planner", Kind: "text", Summary: "plan 100% ready"},
		{Worker: "planner", Kind: "approval_request", Detail: `{"request_id":11}`},
		{Worker: "planner", Kind: "result", Summary: "plan-r1", InputTokens: intPtr(30), OutputTokens: intPtr(10)},
		{NodeID: &intentID, Worker: "work#1", Kind: "model", Summary: "m-w1-old"},
		{NodeID: &intentID, Worker: "work#1", Kind: "model", Summary: "m-w1-new"},
		{NodeID: &intentID, Worker: "work#1", Kind: "tool_result", Tool: "bash", Summary: "w1-t1"},
		{NodeID: &intentID, Worker: "work#1", Kind: "usage", Summary: "u-w1", InputTokens: intPtr(999), OutputTokens: intPtr(999)},
		{NodeID: &intentID, Worker: "work#1", Kind: "approval_request", Detail: `{"request_id":22}`},
		{NodeID: &intentID, Worker: "work#1", Kind: "result", Summary: "w1-r1", InputTokens: intPtr(50), OutputTokens: intPtr(25)},
		{NodeID: &intent2ID, Worker: "work#1", Kind: "text", Summary: "other-intent"},
		{Worker: "mainagent", Kind: "model", Summary: "m-main-2"},
		{Worker: "mainagent", Kind: "text", Summary: "main-t2"},
		{Worker: "mainagent", Kind: "text", Summary: "main-t3"},
	}
	for i := range rows {
		check(g.AppendActivity(ctx, &rows[i]))
	}

	// mainagent excludes model and usage, includes human and mainagent.
	mainPage, more, err := g.ActivityPage(ctx, ActivityPageFilter{Session: "mainagent", Limit: 2})
	check(err)
	if !more || len(mainPage) != 2 || mainPage[0].Summary != "main-t2" || mainPage[1].Summary != "main-t3" {
		t.Fatalf("unexpected main tail: more=%v len=%d items=%+v", more, len(mainPage), mainPage)
	}
	mainOlder, more, err := g.ActivityPage(ctx, ActivityPageFilter{Session: "mainagent", Before: mainPage[0].ID, Limit: 2})
	check(err)
	if more || len(mainOlder) != 2 || mainOlder[0].Summary != "hello" || mainOlder[1].Summary != "main-r1" {
		t.Fatalf("unexpected main older: more=%v len=%d items=%+v", more, len(mainOlder), mainOlder)
	}

	// planner excludes model and usage.
	planPage, more, err := g.ActivityPage(ctx, ActivityPageFilter{Session: "planner", Limit: 10})
	check(err)
	if more || len(planPage) != 3 || planPage[0].Summary != "plan 100% ready" {
		t.Fatalf("unexpected planner page: more=%v items=%+v", more, planPage)
	}

	// worker session filters by intent_id and excludes model/usage.
	w1Page, more, err := g.ActivityPage(ctx, ActivityPageFilter{Session: fmt.Sprintf("%d", intentID), Limit: 10})
	check(err)
	if more || len(w1Page) != 3 || w1Page[0].Summary != "w1-t1" || w1Page[2].Summary != "w1-r1" {
		t.Fatalf("unexpected worker page: more=%v items=%+v", more, w1Page)
	}

	// all excludes model, keeps usage.
	allPage, more, err := g.ActivityPage(ctx, ActivityPageFilter{Session: "all", Limit: 5})
	check(err)
	if !more || len(allPage) != 5 {
		t.Fatalf("unexpected all tail: more=%v len=%d", more, len(allPage))
	}

	// literal % search in query.
	pctPage, more, err := g.ActivityPage(ctx, ActivityPageFilter{Session: "all", Query: "100%", Limit: 10})
	check(err)
	if more || len(pctPage) != 1 || pctPage[0].Summary != "plan 100% ready" {
		t.Fatalf("unexpected percent search: more=%v items=%+v", more, pctPage)
	}
	noMatch, _, err := g.ActivityPage(ctx, ActivityPageFilter{Session: "all", Query: "100%xyz", Limit: 10})
	check(err)
	if len(noMatch) != 0 {
		t.Fatalf("expected no match for literal %% filter, got %+v", noMatch)
	}

	// invalid session returns ErrInvalidActivitySession.
	if _, _, err := g.ActivityPage(ctx, ActivityPageFilter{Session: "bogus"}); !errors.Is(err, ErrInvalidActivitySession) {
		t.Fatalf("expected ErrInvalidActivitySession, got %v", err)
	}

	// ActivitySummary aggregates result tokens, latest models, approvals, and last_id.
	sum, err := g.ActivitySummary(ctx)
	check(err)
	wantLastID := rows[len(rows)-1].ID
	if sum.LastID != wantLastID {
		t.Fatalf("LastID = %d, want %d", sum.LastID, wantLastID)
	}
	// result tokens: (100+20) + (30+10) + (50+25) = 235
	if sum.Tokens != 235 {
		t.Fatalf("Tokens = %d, want 235", sum.Tokens)
	}
	if sum.Models["mainagent"].Model != "m-main-2" ||
		sum.Models["planner"].Model != "m-plan-1" ||
		sum.Models[fmt.Sprintf("%d", intentID)].Model != "m-w1-new" {
		t.Fatalf("unexpected models: %+v", sum.Models)
	}
	if sum.Approvals["11"] != "planner" || sum.Approvals["22"] != fmt.Sprintf("%d", intentID) {
		t.Fatalf("unexpected approvals: %+v", sum.Approvals)
	}

	// ConvActivityPage excludes model/usage and sets has_more accurately.
	conv, err := s.CreateConversation(ctx, &p.ID, "assistant", "conv-page", nil)
	check(err)
	convRows := []Activity{
		{Worker: "assistant", Kind: "user", Summary: "u1"},
		{Worker: "assistant", Kind: "model", Summary: "m1"},
		{Worker: "assistant", Kind: "usage", Summary: "us1"},
		{Worker: "assistant", Kind: "text", Summary: "t1"},
		{Worker: "assistant", Kind: "result", Summary: "r1"},
	}
	for i := range convRows {
		check(s.AppendConvActivity(ctx, conv.ID, &convRows[i]))
	}
	cPage, cMore, err := s.ConvActivityPage(ctx, conv.ID, 0, 2)
	check(err)
	if !cMore || len(cPage) != 2 || cPage[0].Summary != "t1" || cPage[1].Summary != "r1" {
		t.Fatalf("unexpected conv tail: more=%v items=%+v", cMore, cPage)
	}
	cOlder, cMore, err := s.ConvActivityPage(ctx, conv.ID, cPage[0].ID, 2)
	check(err)
	if cMore || len(cOlder) != 1 || cOlder[0].Summary != "u1" {
		t.Fatalf("unexpected conv older: more=%v items=%+v", cMore, cOlder)
	}

	// ActivitySummary.Todos returns latest valid TodoWrite per session and skips errors/malformed inputs.
	todoRows := []Activity{
		{Worker: "planner", Kind: "tool_use", Tool: "TodoWrite", ToolUseID: "tp-1", Detail: `{"todos":[{"content":"Old plan","status":"pending"}]}`},
		{Worker: "planner", Kind: "tool_use", Tool: "TodoWrite", ToolUseID: "tp-2", Detail: `{"todos":[{"content":"Plan A","status":"completed"},{"content":"Plan B","status":"in_progress"}]}`},
		{Worker: "planner", Kind: "tool_use", Tool: "TodoWrite", ToolUseID: "tp-err", Detail: `{"todos":[{"content":"Broken","status":"pending"}]}`},
		{Worker: "planner", Kind: "tool_result", Tool: "TodoWrite", ToolUseID: "tp-err", IsError: true, Summary: "failed"},
		{NodeID: &intentID, Worker: "work#1", Kind: "tool_use", Tool: "TodoWrite", ToolUseID: "tw-1", Detail: `{"todos":[{"content":"Step 1","status":"completed"}]}`},
		{NodeID: &intentID, Worker: "work#1", Kind: "tool_use", Tool: "TodoWrite", ToolUseID: "tw-bad", Detail: `{"todos":`},
	}
	for i := range todoRows {
		check(g.AppendActivity(ctx, &todoRows[i]))
	}
	sumWithTodos, err := g.ActivitySummary(ctx)
	check(err)
	if got := sumWithTodos.Todos["planner"]; len(got.Items) != 2 || got.Items[0].Content != "Plan A" || got.Items[1].Status != "in_progress" {
		t.Fatalf("unexpected planner todos: %+v", got)
	}
	if got := sumWithTodos.Todos[fmt.Sprintf("%d", intentID)]; len(got.Items) != 1 || got.Items[0].Content != "Step 1" {
		t.Fatalf("unexpected worker todos: %+v", got)
	}

	// ConvLatestTodos picks latest valid TodoWrite and ignores failed/malformed calls.
	convTodoRows := []Activity{
		{Worker: "assistant", Kind: "tool_use", Tool: "TodoWrite", ToolUseID: "tc-1", Detail: `{"todos":[{"content":"Old chat todo","status":"pending"}]}`},
		{Worker: "assistant", Kind: "tool_use", Tool: "TodoWrite", ToolUseID: "tc-2", Detail: `{"todos":[{"content":"Check logs","status":"completed"},{"content":"Reply user","status":"in_progress"}]}`},
		{Worker: "assistant", Kind: "tool_use", Tool: "TodoWrite", ToolUseID: "tc-err", Detail: `{"todos":[{"content":"Errored","status":"pending"}]}`},
		{Worker: "assistant", Kind: "tool_result", Tool: "TodoWrite", ToolUseID: "tc-err", IsError: true, Summary: "failed"},
		{Worker: "assistant", Kind: "tool_use", Tool: "TodoWrite", ToolUseID: "tc-bad", Detail: `{}`},
	}
	for i := range convTodoRows {
		check(s.AppendConvActivity(ctx, conv.ID, &convTodoRows[i]))
	}
	convTodos, err := s.ConvLatestTodos(ctx, conv.ID)
	check(err)
	if convTodos == nil || len(convTodos.Items) != 2 || convTodos.Items[0].Content != "Check logs" || convTodos.Items[1].Status != "in_progress" {
		t.Fatalf("unexpected conv todos: %+v", convTodos)
	}
}

func intPtr(v int) *int { return &v }
