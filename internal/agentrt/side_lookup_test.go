package agentrt

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/llmpool"
	"github.com/wingbywings/Aegiss/sidequestion"
)

func TestSideLookupIsolation(t *testing.T) {
	p := sidequestion.Parent{IntentID: 3, AttemptID: 9}
	for _, q := range []sidequestion.Source{{Kind: "Bash"}, {Kind: "node", ID: 8}, {Kind: "trace", ID: 1, Query: "anything"}, {Kind: "excerpt", ID: 1, Offset: -1}, {Kind: "facts", Query: "unscoped"}, {Kind: "receipts", Before: -1}} {
		if db.ValidSideLookup(p, q) {
			t.Fatal(q)
		}
	}
	for _, o := range []SideOptions{{Inspect: true, Lookups: []sidequestion.Source{{Kind: "trace"}}}, {Lookups: make([]sidequestion.Source, 4)}} {
		if o.Validate(p) == nil {
			t.Fatal(o)
		}
	}
	for _, raw := range []string{`{"intent_id":4}`, `{"attempt_id":1}`, `{"path":"report.md"}`, `{"query":"x"} {}`, `null`} {
		fake := &stubProvider{handler: func(int, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			return llm.Message{Content: []llm.ContentBlock{{Type: llm.BlockToolUse, Name: "trace", Input: json.RawMessage(raw)}}}, "tool_use", llm.Usage{}, nil
		}}
		r := NewSideQuestionRunner(nil, fake, sidequestion.Model{})
		if q, _, ok := r.selectLookups(t.Context(), p, "query", db.SideEvidence{}); ok || len(q) != 0 {
			t.Fatal(raw)
		}
	}
}
func TestSideIndependentCircuitBreaker(t *testing.T) {
	reg := llmpool.NewRegistry(nil, nil)
	fake := &stubProvider{handler: func(int, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
		return llm.Message{}, "", llm.Usage{}, errors.New("status 402")
	}}
	pool := llmpool.New([]*llmpool.Member{{ID: 1, Name: "fixture", Prov: fake}}, reg)
	runner := NewSideQuestionRunner(nil, pool, sidequestion.Model{})
	if _, _, _, err := runner.prov.Complete(context.Background(), llm.CompletionRequest{}); err == nil {
		t.Fatal("expected failure")
	}
	if reg.IsOpen(1) || len(reg.Snapshot()) != 0 {
		t.Fatal("side answer changed parent model health")
	}
}
func TestSideReportBudget(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"pause_report": map[string]any{"state": "ready", "items": []string{strings.Repeat("很长", 4000)}}, "revision": 2})
	r := db.SideEvidence{Status: raw, Lookups: []json.RawMessage{json.RawMessage(`{"id":700}`)}}
	got, short := sideReportText(r, 1024)
	if !short || !json.Valid([]byte(got)) || len(got) > 1024 || !strings.Contains(got, "ready") || !strings.Contains(got, "700") {
		t.Fatal("lost high priority evidence")
	}
}
