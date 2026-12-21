package agentrt

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestDraftKnowledgeSanitizesContextAndProposal(t *testing.T) {
	in := KnowledgeDraftRequest{
		Locale: "zh", Offset: 480, Message: "改为双语 secret",
		History: []KnowledgeDraftTurn{{User: "周报 secret", Reply: "secret 用什么语言？"}},
		Previous: &db.KnowledgeForm{
			Subject: "周报", Predicate: "语言", Body: "中文 secret", Evidence: "secret",
			SourceTask: 9, Artifact: 42,
		},
	}
	clean := func(s string) string { return strings.ReplaceAll(s, "secret", "[REDACTED]") }
	model := &stubProvider{handler: func(_ int, r llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
		if len(r.Tools) != 0 || len(r.Messages) != 1 || r.Thinking != "disabled" {
			t.Fatal("unexpected tools or unrelated context")
		}
		raw := r.Messages[0].Text()
		var sent KnowledgeDraftRequest
		if err := json.Unmarshal([]byte(raw), &sent); err != nil || strings.Contains(raw, "secret") ||
			len(sent.History) != 1 || sent.Previous == nil || sent.Previous.Body != "中文 [REDACTED]" ||
			sent.Previous.SourceTask != 0 || sent.Previous.Artifact != 0 || sent.Message != "改为双语 [REDACTED]" {
			t.Fatalf("unexpected prompt: %s", raw)
		}
		body := `{"reply":"请确认 secret","draft":{"subject":" 周报 ","predicate":"语言","category":"preference","body":"双语 secret","source_task":12,"artifact_id":88}}`
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("```json\n" + body + "\n```")}}, "", llm.Usage{}, nil
	}}
	out, err := DraftKnowledge(t.Context(), model, in, clean)
	d := out.Draft
	if err != nil || d == nil || out.Reply != "请确认 [REDACTED]" || d.Subject != "周报" || d.Body != "双语 [REDACTED]" ||
		d.Category != "preference" || d.Evidence != "用户手动确认" || d.SourceTask != 0 || d.Artifact != 0 {
		t.Fatalf("unexpected draft: %+v, %v", d, err)
	}
}

func TestDraftKnowledgeValidation(t *testing.T) {
	in := KnowledgeDraftRequest{Locale: "en", Message: "reports"}
	model := &stubProvider{}
	for _, invalid := range []KnowledgeDraftRequest{
		{Locale: "en", Message: " "},
		{Locale: "en", Message: strings.Repeat("字", 2001)},
		{Locale: "en", Message: "reports", History: make([]KnowledgeDraftTurn, 9)},
		{Locale: "en", Message: "reports", Previous: &db.KnowledgeForm{}},
	} {
		if _, err := DraftKnowledge(t.Context(), model, invalid, nil); !errors.Is(err, db.ErrKnowledge) {
			t.Fatalf("invalid request accepted: %v", err)
		}
	}
	for _, body := range []string{
		`{"reply":""}`,
		`{"reply":"done","draft":{"body":"missing subject"}}`,
		`{"reply":"done","draft":{"subject":"a","predicate":"b","body":"c","category":"other"}}`,
		`{"reply":"done","draft":{"subject":"a","predicate":"b","body":"c","expires_at":"Friday"}}`,
	} {
		model.handler = func(_ int, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(body)}}, "", llm.Usage{}, nil
		}
		if out, err := DraftKnowledge(t.Context(), model, in, nil); err == nil || errors.Is(err, db.ErrKnowledge) || out.Draft != nil {
			t.Fatalf("invalid model output not rejected: %s", body)
		}
	}
}

func TestDraftKnowledgeCandidate(t *testing.T) {
	candidate := &db.KnowledgeCandidate{Category: "warning", Body: strings.Repeat("字", 1594) + "secret", Evidence: "检查 secret " + strings.Repeat("证", 780)}
	in := KnowledgeDraftRequest{Locale: "zh", Candidate: candidate, Message: "do not include", History: []KnowledgeDraftTurn{{User: "unrelated"}}}
	clean := func(s string) string { return strings.ReplaceAll(s, "secret", "***") }
	body := `{"reply":"请核对","draft":{"subject":"报表","predicate":"导出","body":"导出失败 secret","category":"fact","object":"表格","source_task":666,"artifact_id":7,"evidence":"invented"}}`
	in.Thinking = "enabled"
	model := &stubProvider{handler: func(_ int, r llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
		if len(r.Tools) != 0 || len(r.Messages) != 1 || r.Thinking != "enabled" || !strings.Contains(strings.Join(r.System, " "), "Prefill") {
			t.Fatal("expected only a candidate review request")
		}
		want := db.KnowledgeCandidate{Category: "warning", Body: clean(candidate.Body), Evidence: clean(candidate.Evidence)}
		raw, _ := json.Marshal(want)
		if r.Messages[0].Text() != string(raw) {
			t.Fatal("unexpected candidate payload")
		}
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(body)}}, "", llm.Usage{}, nil
	}}
	out, err := DraftKnowledge(t.Context(), model, in, clean)
	d := out.Draft
	if err != nil || d == nil || d.Category != "warning" || d.Evidence != clean(candidate.Evidence) ||
		d.Body != "导出失败 ***" || d.Kind != "concept" || d.ObjectKind != "concept" || d.SourceTask != 0 || d.Artifact != 0 ||
		d.Applies != "" || d.ExpiresAt != nil || len(d.Aliases) != 0 {
		t.Fatalf("invalid candidate draft: %+v, %v", d, err)
	}
	body = `{"reply":"more information?","draft":null}`
	if _, err := DraftKnowledge(t.Context(), model, in, clean); err == nil {
		t.Fatal("missing candidate draft accepted")
	}
}
