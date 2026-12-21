package agentrt

import (
	"context"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

func TestP15ResearchPlanner(t *testing.T) {
	var response string
	var calls int
	provider := &stubProvider{handler: func(_ int, r llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
		calls++
		if len(r.Tools) != 0 || len(r.Messages) != 1 || r.Thinking != "disabled" || r.Messages[0].Text() != "跟踪 ***" || !strings.Contains(strings.Join(r.System, " "), "language: zh") {
			t.Fatal("unexpected input")
		}
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(response)}}, "", llm.Usage{}, nil
	}}
	run := func(message string) (ResearchProposal, error) {
		return DraftResearch(context.Background(), provider, message, "zh-CN", func(s string) string { return strings.ReplaceAll(s, "secret", "***") }, "")
	}
	if _, err := run(strings.Repeat("a", 4001)); err == nil || calls != 0 {
		t.Fatal("long input sent")
	}
	response = `{"reply":"需要跟踪什么？","draft":null}`
	if out, err := run("跟踪 secret"); err != nil || out.Reply == "" || out.Draft != nil {
		t.Fatal(out, err)
	}
	response = `{"reply":"核对","draft":{"title":"secret","subjects":["产品"],"metrics":["现价"]}}`
	if out, err := run("跟踪 secret"); err != nil || out.Draft == nil || out.Draft.Title != "***" {
		t.Fatal(out, err)
	}
	response = `{"reply":"核对","draft":{"title":"研究","subjects":["产品"],"metrics":["现价"],"interval":{"unit":"hours","every":6}}}`
	if out, err := run("跟踪 secret"); err != nil || out.Draft == nil || out.Draft.Interval == nil || out.Draft.Interval.Unit != "hours" || out.Draft.Interval.Every != 6 {
		t.Fatal(out, err)
	}
	mixed := strings.Replace(response, `"interval":`, `"weekly":{"weekday":1,"at":"09:00"},"interval":`, 1)
	for _, v := range []string{mixed, strings.Replace(response, `"every":6`, `"every":0`, 1), "", "text", response + "{}", `{"reply":"x","draft":{"title":"A","subjects":["x"],"metrics":["m"],"auto_start":true}}`, `{"reply":"x","draft":{"title":"A","subjects":["x"],"metrics":[]}}`} {
		response = v
		if _, err := run("跟踪 secret"); err == nil {
			t.Fatal("accepted", v)
		}
	}
}
