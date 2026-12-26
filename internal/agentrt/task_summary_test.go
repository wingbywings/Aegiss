package agentrt

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

type stubSummaryProvider struct {
	text    string
	err     error
	lastReq llm.CompletionRequest
}

func (s *stubSummaryProvider) Complete(_ context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	s.lastReq = req
	if s.err != nil {
		return llm.Message{}, "", llm.Usage{}, s.err
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(s.text)}}, "end_turn", llm.Usage{}, nil
}

func (s *stubSummaryProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(func(llm.StreamEvent, error) bool) {}
}

type stubSummaryStore struct {
	graphStore
	nodes []*db.ExplorationNode
	edges []db.ExplorationEdge
}

func (s *stubSummaryStore) ListNodes(context.Context) ([]*db.ExplorationNode, error) {
	return s.nodes, nil
}

func (s *stubSummaryStore) ListEdges(context.Context) ([]db.ExplorationEdge, error) {
	return s.edges, nil
}

func mustRawJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSynthesizeTaskSummary(t *testing.T) {
	prov := &stubSummaryProvider{text: "已完成 Q4 竞品价格分析，核心产品平均下调 8%。"}
	p := NewPlanner(PlannerConfig{Provider: prov})
	exp := &db.Exploration{
		ID:           10,
		Revision:     2,
		Goal:         "分析 Q4 竞品价格变化",
		Description:  "对比五款主力产品的季度定价并给出建议",
		OutputLocale: "zh",
	}
	store := &stubSummaryStore{
		nodes: []*db.ExplorationNode{
			{ID: 1, Revision: 1, Kind: db.NodeKindGoal, State: db.StateGoalMet, Payload: mustRawJSON(t, map[string]any{"summary": "旧修订目标"})},
			{ID: 2, Revision: 2, Kind: db.NodeKindGoal, State: db.StateGoalMet, Payload: mustRawJSON(t, map[string]any{"summary": "采集五款竞品定价", "resolution": "五款产品均已完成最新定价核对"})},
			{ID: 3, Revision: 2, Kind: db.NodeKindGoal, State: db.StateGoalMet, Payload: mustRawJSON(t, map[string]any{"summary": "输出定价策略建议"})},
			{ID: 4, Revision: 2, Kind: db.NodeKindFact, State: db.StateFactConfirmed, Payload: mustRawJSON(t, map[string]any{"summary": "A 产品降价 12%", "detail": "A 产品由 100 调整为 88"})},
			{ID: 5, Revision: 2, Kind: db.NodeKindFact, State: db.StateFactConfirmed, Payload: mustRawJSON(t, map[string]any{"summary": "建议跟进分层折扣"})},
		},
		edges: []db.ExplorationEdge{
			{SrcID: 4, DstID: 2, Rel: "proves"},
			{SrcID: 5, DstID: 3, Rel: "proves"},
		},
	}

	got := p.synthesizeTaskSummary(context.Background(), exp, store, "fallback")
	if got != prov.text {
		t.Fatalf("got %q, want %q", got, prov.text)
	}
	if len(prov.lastReq.Messages) != 1 {
		t.Fatalf("expected 1 prompt message, got %d", len(prov.lastReq.Messages))
	}
	prompt := prov.lastReq.Messages[0].Text()
	for _, want := range []string{
		"Simplified Chinese",
		"Omit all process and intermediate data",
		"separate companion report",
		"plain, natural, human-friendly language",
		"decision-making",
		"Do NOT list evidence filenames",
		"Strictly avoid internal IDs",
		"分析 Q4 竞品价格变化",
		"采集五款竞品定价",
		"输出定价策略建议",
		"A 产品降价 12%",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "旧修订目标") {
		t.Fatalf("prompt should not include older revision goal:\n%s", prompt)
	}
}

func TestSynthesizeTaskSummaryFallbackAndEnglishLocale(t *testing.T) {
	exp := &db.Exploration{
		ID:           11,
		Revision:     1,
		Goal:         "Compare cloud pricing",
		OutputLocale: "en",
	}
	store := &stubSummaryStore{
		nodes: []*db.ExplorationNode{
			{ID: 1, Revision: 1, Kind: db.NodeKindGoal, State: db.StateGoalMet, Payload: mustRawJSON(t, map[string]any{"summary": "Collect rates"})},
		},
	}

	// Error falls back
	errProv := &stubSummaryProvider{err: errors.New("boom")}
	if got := NewPlanner(PlannerConfig{Provider: errProv}).synthesizeTaskSummary(context.Background(), exp, store, "fallback"); got != "fallback" {
		t.Fatalf("error fallback got %q", got)
	}
	if !strings.Contains(errProv.lastReq.Messages[0].Text(), "Match the language of the task goal") {
		t.Fatalf("expected English/match-language rule in prompt")
	}

	// Empty text falls back
	emptyProv := &stubSummaryProvider{text: "   "}
	if got := NewPlanner(PlannerConfig{Provider: emptyProv}).synthesizeTaskSummary(context.Background(), exp, store, "fallback"); got != "fallback" {
		t.Fatalf("empty fallback got %q", got)
	}
}

func TestSummaryReportPromptRequirements(t *testing.T) {
	for _, want := range []string{
		"omit all process and intermediate data",
		"separate companion report file",
		"final, decision-useful data",
		"plain, human-friendly language",
		"next_period_notes",
	} {
		if !strings.Contains(plannerDefaultPrompt, want) {
			t.Fatalf("plannerDefaultPrompt missing %q", want)
		}
	}
	for _, want := range []string{
		"omit all process and intermediate data",
		"separate companion report file",
		"final data that directly supports conclusions or decisions",
		"plain, clear, human-friendly language",
	} {
		if !strings.Contains(workerDefaultPrompt, want) {
			t.Fatalf("workerDefaultPrompt missing %q", want)
		}
	}
	for _, want := range []string{
		"final decision-useful conclusions",
		"plain, human-friendly language",
		"omit raw process/intermediate data",
	} {
		if !strings.Contains(mainAgentDefaultPrompt, want) {
			t.Fatalf("mainAgentDefaultPrompt missing %q", want)
		}
	}
	for _, want := range []string{
		"plain-language main summary report",
		"omits all process/intermediate data",
		"final decision-useful data",
		"separate companion report or next_period_notes",
	} {
		if !strings.Contains(researchPlanningPrompt, want) {
			t.Fatalf("researchPlanningPrompt missing %q", want)
		}
	}
	schemaRaw, err := json.Marshal(NewToolSet(nil, "planner").proveGoalTool().InputSchema())
	if err != nil {
		t.Fatal(err)
	}
	schema := string(schemaRaw)
	for _, want := range []string{
		"plain-language summary",
		"decision-useful data",
		"omit process logs",
		"technical jargon",
	} {
		if !strings.Contains(schema, want) {
			t.Fatalf("prove_goal schema missing %q: %s", want, schema)
		}
	}
}
