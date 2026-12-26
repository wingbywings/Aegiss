package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func okReceiptResult(body string) toolreceipt.Result {
	status := 200
	r := toolreceipt.Result{HTTPStatus: &status}
	r.Data([]byte(body))
	return r
}

func TestResearchAgentToolRepair(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "research", "research")
	if err != nil {
		t.Fatal(err)
	}
	scope := db.ResearchScope{
		Objective:       "Scan arbitrage pairs",
		DeliverableSpec: "Include URLs, YES/NO descriptions, prices and profits",
		RecordKey:       "pair_key",
	}
	series, _, exp, err := s.CreateResearch(ctx, db.ResearchStart{ProjectID: p.ID, Title: "study", Scope: scope})
	if err != nil {
		t.Fatal(err)
	}
	g := s.ExplorationGraph(exp.ID)
	if _, err = g.AddNode(ctx, "intent", map[string]any{"summary": "collect"}, 0, "open", "planner"); err != nil {
		t.Fatal(err)
	}
	n, err := g.ClaimNextIntent(ctx, "work#1")
	if err != nil {
		t.Fatal(err)
	}
	attempt := db.WithExecution(ctx, n.Revision, n.AttemptID)
	rid, err := g.BeginReceipt(attempt, n.ID, "polymarket_market")
	if err != nil {
		t.Fatal(err)
	}
	if err = g.FinishReceipt(attempt, rid, "ok", okReceiptResult("ok")); err != nil {
		t.Fatal(err)
	}
	if err = g.SetIntentState(attempt, n.ID, []string{"running"}, "done", "ok"); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	cfg := AssemblyConfig{Store: s, TaskID: exp.ID, ProjectID: p.ID, AgentRole: "planner", WorkDir: root}
	set, err := AssembleSessionTools(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer set.Cleanup()

	schema, _ := json.Marshal(cfg.researchSubmitTool().InputSchema())
	if !strings.Contains(string(schema), "headline") || !strings.Contains(string(schema), "report_file") || !strings.Contains(string(schema), "records") {
		t.Fatal(string(schema))
	}
	rc := callSession(t, ctx, set, root, "research_context", map[string]any{})
	if rc.IsError || !strings.Contains(rc.Flatten(), "current_receipts") || !strings.Contains(rc.Flatten(), "pair_key") {
		t.Fatal(rc.Flatten())
	}
	bad := callSession(t, ctx, set, root, "research_submit", json.RawMessage(`{"data":{"bogus":"x"}}`))
	if !bad.IsError || !strings.Contains(bad.Flatten(), "bogus") {
		t.Fatal(bad)
	}

	// Missing report and receipts -> draft
	first := callSession(t, ctx, set, root, "research_submit", map[string]any{
		"data": map[string]any{"headline": "Initial finding"},
	})
	var feedback struct {
		Repair int64 `json:"repair_version_id"`
	}
	if !first.IsError || json.Unmarshal([]byte(first.Flatten()), &feedback) != nil || feedback.Repair == 0 {
		t.Fatal(first.Flatten())
	}

	// Repair merges headline and validates with report + receipt
	second := callSession(t, ctx, set, root, "research_submit", map[string]any{
		"repair_version_id": feedback.Repair,
		"data": map[string]any{
			"report_markdown": "# Arbitrage Report\n\nFound 1 pair.",
			"records":         []map[string]any{{"pair_key": "BTC|48000", "net_profit": 0.02}},
			"evidence":        map[string]any{"receipt_ids": []int64{rid}},
		},
	})
	if second.IsError || !strings.Contains(second.Flatten(), "validated") {
		t.Fatal(second.Flatten())
	}
	all, err := s.ResearchVersions(ctx, p.ID, series.ID)
	if err != nil || len(all) != 2 || all[0].Status != "draft" || all[1].Status != "validated" {
		t.Fatal(err, len(all))
	}
}

type correctionModel struct {
	planningProvider
	step int
	rid  int64
}

func (m *correctionModel) Complete(_ context.Context, r llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	m.step++
	reply := func(block llm.ContentBlock, stop string) (llm.Message, string, llm.Usage, error) {
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{block}}, stop, llm.Usage{}, nil
	}
	call := func(input string) (llm.Message, string, llm.Usage, error) {
		return reply(llm.ContentBlock{Type: llm.BlockToolUse, ID: fmt.Sprintf("submit%d", m.step), Name: "research_submit", Input: json.RawMessage(input)}, "tool_use")
	}
	if m.step == 1 {
		return call(`{"data":{"headline":"Draft"}}`)
	}
	for _, block := range r.Messages[len(r.Messages)-1].Content {
		if block.Type != llm.BlockToolResult || len(block.Content) == 0 {
			continue
		}
		raw := block.Content[0].Text
		var feedback struct {
			Repair int64 `json:"repair_version_id"`
			OK     bool  `json:"ok"`
		}
		if json.Unmarshal([]byte(raw), &feedback) != nil {
			continue
		}
		if m.step == 2 && block.IsError && feedback.Repair > 0 && strings.Contains(raw, "missing_report") {
			return call(fmt.Sprintf(`{"repair_version_id":%d,"data":{"report_markdown":"# Report","evidence":{"receipt_ids":[%d]}}}`, feedback.Repair, m.rid))
		}
		if m.step == 3 && !block.IsError && feedback.OK {
			return reply(llm.TextBlock("validated"), "end_turn")
		}
	}
	return llm.Message{}, "", llm.Usage{}, fmt.Errorf("unexpected feedback on step %d", m.step)
}

func TestResearchCorrectionSession(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "repair", "repair")
	if err != nil {
		t.Fatal(err)
	}
	series, _, exp, err := s.CreateResearch(ctx, db.ResearchStart{
		ProjectID: p.ID,
		Title:     "session",
		Scope:     db.ResearchScope{Objective: "Loop objective"},
	})
	if err != nil {
		t.Fatal(err)
	}
	g := s.ExplorationGraph(exp.ID)
	if _, err = g.AddNode(ctx, "intent", map[string]any{"summary": "collect"}, 0, "open", "planner"); err != nil {
		t.Fatal(err)
	}
	n, err := g.ClaimNextIntent(ctx, "work#1")
	if err != nil {
		t.Fatal(err)
	}
	attempt := db.WithExecution(ctx, n.Revision, n.AttemptID)
	rid, err := g.BeginReceipt(attempt, n.ID, "kalshi_market")
	if err != nil {
		t.Fatal(err)
	}
	if err = g.FinishReceipt(attempt, rid, "ok", okReceiptResult("ok")); err != nil {
		t.Fatal(err)
	}
	if err = g.SetIntentState(attempt, n.ID, []string{"running"}, "done", "ok"); err != nil {
		t.Fatal(err)
	}

	cfg := AssemblyConfig{Store: s, TaskID: exp.ID, ProjectID: p.ID, AgentRole: "planner", WorkDir: t.TempDir()}
	model := &correctionModel{rid: rid}
	session := agentcore.NewSession(agentcore.Options{
		Provider:               model,
		WorkingDir:             cfg.WorkDir,
		Tools:                  cfg.researchTools(),
		NonStreaming:           true,
		PermissionMode:         permission.ModeBypass,
		DisableBackgroundTasks: true,
		MaxTurns:               4,
	})
	defer session.Close()
	for _, err := range session.Prompt(ctx, "Submit and correct this period.") {
		if err != nil {
			t.Fatal(err)
		}
	}
	versions, err := s.ResearchVersions(ctx, p.ID, series.ID)
	if err != nil || model.step != 3 || len(versions) != 2 || versions[0].Status != "draft" || versions[1].Status != "validated" {
		t.Fatal(err, model.step, len(versions))
	}
}
