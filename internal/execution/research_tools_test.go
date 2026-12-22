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
)

func TestResearchAgentToolRepair(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "research", "research")
	if err != nil {
		t.Fatal(err)
	}
	scope := db.ResearchScope{}
	for i := 1; i <= 7; i++ {
		scope.Products = append(scope.Products, db.ResearchProductRef{ID: fmt.Sprintf("p%d", i), Name: fmt.Sprintf("Item %d", i)})
	}
	for i := 1; i <= 10; i++ {
		scope.Metrics = append(scope.Metrics, db.ResearchMetricRef{ID: fmt.Sprintf("m%d", i), Name: fmt.Sprintf("Measure %d", i)})
	}
	series, _, exp, err := s.CreateResearch(ctx, db.ResearchStart{ProjectID: p.ID, Title: "study", Scope: scope})
	if err != nil {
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
	if !strings.Contains(string(schema), "receipt_ids") || !strings.Contains(string(schema), "not_applicable") {
		t.Fatal(string(schema))
	}
	context := callSession(t, ctx, set, root, "research_context", map[string]any{})
	if context.IsError || !strings.Contains(context.Flatten(), "current_receipts") || !strings.Contains(context.Flatten(), "m10") {
		t.Fatal(context.Flatten())
	}
	bad := callSession(t, ctx, set, root, "research_submit", json.RawMessage(`{"data":{"bogus":"x"}}`))
	if !bad.IsError || !strings.Contains(bad.Flatten(), "bogus") || strings.Contains(bad.Flatten(), "Submit failed") {
		t.Fatal(bad)
	}
	unknown := callSession(t, ctx, set, root, "research_submit", json.RawMessage(`{"data":{"products":[{"id":"p1","metrics":[{"id":"m1","status":"verified","evidence":{"gaps":["x"],"receipt_ids":[1]}}]}]}}`))
	if !unknown.IsError || !strings.Contains(unknown.Flatten(), "gaps") || !strings.Contains(unknown.Flatten(), "receipt_ids") {
		t.Fatal(unknown)
	}
	typed := callSession(t, ctx, set, root, "research_submit", json.RawMessage(`{"data":{"products":[{"id":"p1","metrics":[{"id":"m1","status":"verified","evidence":{"receipt_ids":["1996"]}}]}]}}`))
	if !typed.IsError || !strings.Contains(typed.Flatten(), "receipt_ids") {
		t.Fatal(typed)
	}
	invalid := callSession(t, ctx, set, root, "research_submit", json.RawMessage(`{"data":{"products":[{"id":"p1","metrics":[{"id":"m1"}]}]}}`))
	var feedback struct {
		Repair int64 `json:"repair_version_id"`
	}
	if !invalid.IsError || json.Unmarshal([]byte(invalid.Flatten()), &feedback) != nil || feedback.Repair == 0 || !strings.Contains(invalid.Flatten(), "invalid_status") || !strings.Contains(invalid.Flatten(), "incomplete_metrics") || !strings.Contains(invalid.Flatten(), "incomplete_products") {
		t.Fatal(invalid)
	}
	for i, row := range scope.Products {
		metrics := []map[string]any{}
		for _, metric := range scope.Metrics {
			metrics = append(metrics, map[string]any{"id": metric.ID, "status": "not_applicable", "reason": "not offered", "source": map[string]string{"id": "test", "collected_at": "2026-03-01T00:00:00Z"}})
		}
		result := callSession(t, ctx, set, root, "research_submit", map[string]any{"repair_version_id": feedback.Repair, "data": map[string]any{"products": []any{map[string]any{"id": row.ID, "metrics": metrics}}}})
		if i < 6 {
			if !result.IsError || json.Unmarshal([]byte(result.Flatten()), &feedback) != nil || feedback.Repair == 0 {
				t.Fatal(result)
			}
		} else if result.IsError || !strings.Contains(result.Flatten(), "validated") {
			t.Fatal(result)
		}
	}
	all, err := s.ResearchVersions(ctx, p.ID, series.ID)
	if err != nil || len(all) != 8 || all[0].Status != "draft" || all[7].Status != "validated" {
		t.Fatal(err, len(all))
	}
}

// An actual planner tool loop with scripted model decisions. The second
// submission depends on the error block and version ID from the first.
type correctionModel struct {
	planningProvider
	step int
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
		return call(`{"data":{"products":[{"id":"p1","metrics":[{"id":"m1"}]}]}}`)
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
		if m.step == 2 && block.IsError && feedback.Repair > 0 && strings.Contains(raw, "invalid_status") {
			return call(fmt.Sprintf(`{"repair_version_id":%d,"data":{"products":[{"id":"p1","metrics":[{"id":"m1","status":"not_applicable","reason":"no listing","source":{"id":"catalog","collected_at":"2026-01-01T00:00:00Z"}}]}]}}`, feedback.Repair))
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
	series, _, exp, err := s.CreateResearch(ctx, db.ResearchStart{ProjectID: p.ID, Title: "session", Scope: db.ResearchScope{Products: []db.ResearchProductRef{{ID: "p1", Name: "one"}}, Metrics: []db.ResearchMetricRef{{ID: "m1", Name: "measure"}}}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := AssemblyConfig{Store: s, TaskID: exp.ID, ProjectID: p.ID, AgentRole: "planner", WorkDir: t.TempDir()}
	model := &correctionModel{}
	session := agentcore.NewSession(agentcore.Options{Provider: model, WorkingDir: cfg.WorkDir, Tools: cfg.researchTools(), NonStreaming: true, PermissionMode: permission.ModeBypass, DisableBackgroundTasks: true, MaxTurns: 4})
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
