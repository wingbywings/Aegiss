package agentrt

import (
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestAuditKnowledge(t *testing.T) {
	pairs := []db.AuditPair{{Hi: db.AuditFact{ID: 7, Subject: "secret", Object: "secret", Predicate: "secret", Body: "secret never write", Applies: "secret"}, Lo: db.AuditFact{ID: 1, Body: "write allowed"}}}
	clean := func(v string) string { return strings.ReplaceAll(v, "secret", "***") }
	valid := `[{"hi":7,"lo":1,"kind":"conflict","confidence":89,"reason":"opposite secret","suggestion":"review secret"}]`
	answer := valid
	model := &stubProvider{handler: func(_ int, r llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
		if len(r.Tools) > 0 || len(r.Messages) != 1 || (r.Thinking != "disabled" && r.Thinking != "enabled") || strings.Contains(r.Messages[0].Text(), "secret") || !strings.Contains(r.Messages[0].Text(), "write allowed") {
			t.Fatal("unexpected audit input")
		}
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(answer)}}, "", llm.Usage{}, nil
	}}
	out, err := AuditKnowledge(t.Context(), model, pairs, clean, "")
	if err != nil || len(out) != 1 || out[0].Reason != "opposite ***" || out[0].Suggestion != "review ***" || pairs[0].Hi.Subject != "secret" {
		t.Fatal(out, err)
	}
	pairs[0].StructuredConflict = true
	answer = strings.Replace(valid, "conflict", "none", 1)
	out, err = AuditKnowledge(t.Context(), model, pairs, clean, "enabled")
	if err != nil || out[0].Reason != "opposite ***" || out[0].Suggestion != "review ***" {
		t.Fatal("missing redacted second opinion", out, err)
	}
	for _, bad := range []string{"invalid", "[]", "null", strings.Replace(valid, "7", "8", 1), strings.Replace(valid, "89", "110", 1), strings.Replace(valid, "conflict", "withdraw", 1), strings.Replace(valid, "review secret", "", 1)} {
		answer = bad
		if _, err = AuditKnowledge(t.Context(), model, pairs, clean, ""); err == nil {
			t.Fatalf("accepted %s", answer)
		}
	}
}
