package agentrt

import (
	"context"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestNormalizeAndContextLocale(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"zh", "zh"},
		{"zh-CN", "zh"},
		{"zh_Hans", "zh"},
		{" EN ", "en"},
		{"en-US", "en"},
		{"en_GB", "en"},
		{"", ""},
		{"fr", ""},
	}
	for _, tc := range cases {
		if got := NormalizeLocale(tc.in); got != tc.want {
			t.Fatalf("NormalizeLocale(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	ctx := WithRequestLocale(context.Background(), "zh-CN")
	if got := RequestLocaleFrom(ctx); got != "zh" {
		t.Fatalf("RequestLocaleFrom = %q, want zh", got)
	}
	if got := RequestLocaleFrom(context.Background()); got != "" {
		t.Fatalf("empty ctx RequestLocaleFrom = %q, want empty", got)
	}
	if got := AllGoalsVerifiedMessage("zh"); got != "所有目标均已验证完成。" {
		t.Fatalf("AllGoalsVerifiedMessage(zh) = %q", got)
	}
	if got := AllGoalsVerifiedMessage("en"); got != "All goals verified." {
		t.Fatalf("AllGoalsVerifiedMessage(en) = %q", got)
	}
}

func TestOutputLanguageGuidanceAndWrapup(t *testing.T) {
	roles := []string{"chat", "mainagent", "goals", "planner", "worker"}
	for _, role := range roles {
		zh := OutputLanguageGuidance("zh", role)
		if !strings.Contains(zh, "Simplified Chinese") || !strings.Contains(zh, "Internal reasoning and tool calls") {
			t.Fatalf("role %s zh guidance missing expected clauses: %q", role, zh)
		}
		if (role == "goals" || role == "planner" || role == "worker") && !strings.Contains(zh, "observed/inferred/passed/failed/blocked") {
			t.Fatalf("role %s zh guidance missing enum preservation: %q", role, zh)
		}
		en := OutputLanguageGuidance("en", role)
		if !strings.Contains(en, "Match the language of the") {
			t.Fatalf("role %s en guidance should follow input language: %q", role, en)
		}
	}

	stZh := wrapupSettlementForTaskWithLocale("planner", nil, true, "zh")
	if !strings.Contains(stZh.Prompt, "Simplified Chinese") || !strings.Contains(stZh.PromptByReason[harness.ReasonTimeout], "Simplified Chinese") {
		t.Fatalf("expected zh wrapup suffix, got %+v", stZh)
	}
	stEn := wrapupSettlementWithLocale("chat", nil, "en")
	if !strings.Contains(stEn.Prompt, "language of the task or user input") {
		t.Fatalf("expected input-language wrapup suffix, got %+v", stEn)
	}
}

func TestGenerateAutoTitleForLocale(t *testing.T) {
	var prompts []string
	prov := &stubProvider{
		handler: func(_ int, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			prompts = append(prompts, req.Messages[0].Text())
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("测试标题")}}, "end_turn", llm.Usage{}, nil
		},
	}
	title := GenerateAutoTitleForLocale(context.Background(), prov, "stub", "Help me debug build.sh", "zh")
	if title != "测试标题" || len(prompts) != 1 || !strings.Contains(prompts[0], "Simplified Chinese") {
		t.Fatalf("zh title mismatch: title=%q prompts=%+v", title, prompts)
	}
	_ = GenerateAutoTitleForLocale(context.Background(), prov, "stub", "Help me debug build.sh", "en")
	if len(prompts) != 2 || !strings.Contains(prompts[1], "same language as the user request") {
		t.Fatalf("en title prompt mismatch: %+v", prompts)
	}
}

func TestChatAndCompactorPreserveCorePromptsWithLocale(t *testing.T) {
	var chatSystems [][]string
	chatProv := &stubProvider{
		handler: func(_ int, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			chatSystems = append(chatSystems, req.System)
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("好的")}}, "end_turn", llm.Usage{}, nil
		},
	}
	dataDir := t.TempDir()
	for i, loc := range []string{"zh", "en"} {
		chat := NewChatAgent(ChatConfig{
			Provider:     chatProv,
			Model:        "stub-model",
			OutputLocale: loc,
			DataDir:      dataDir,
		})
		if _, err := chat.Chat(context.Background(), 0, int64(200+i), "assistant", "hello", 2, 0, nil); err != nil {
			t.Fatalf("chat loc=%s failed: %v", loc, err)
		}
	}
	if len(chatSystems) != 2 {
		t.Fatalf("expected 2 chat calls, got %d", len(chatSystems))
	}
	zhSys := strings.Join(chatSystems[0], "\n")
	if !strings.Contains(zhSys, "Operating guidelines:") || !strings.Contains(zhSys, "Simplified Chinese") {
		t.Fatalf("zh chat system prompt missing core prompt or zh rule: %q", zhSys)
	}
	enSys := strings.Join(chatSystems[1], "\n")
	if !strings.Contains(enSys, "Operating guidelines:") || !strings.Contains(enSys, "Match the language of the user's input") {
		t.Fatalf("en chat system prompt missing core prompt or input-language rule: %q", enSys)
	}

	var compPrompts []string
	comp := NewCompactor(&stubProvider{
		handler: func(_ int, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			compPrompts = append(compPrompts, req.Messages[0].Text())
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("摘要")}}, "end_turn", llm.Usage{}, nil
		},
	}, "stub")
	nodes := map[int64]*db.ExplorationNode{
		1: {ID: 1, Kind: db.NodeKindFact, State: db.StateFactConfirmed, Payload: []byte(`{"summary":"fact 1"}`)},
	}
	_ = comp.summarizeBlock(context.Background(), []int64{1}, nodes, "zh")
	_ = comp.summarizeDigests(context.Background(), []*db.ExplorationNode{{ID: 2, Payload: []byte(`{"summary":"digest 1"}`)}}, "en")
	if len(compPrompts) != 2 || !strings.Contains(compPrompts[0], "Simplified Chinese") || !strings.Contains(compPrompts[1], "language of the nodes") {
		t.Fatalf("unexpected compactor prompts: %+v", compPrompts)
	}
}
