package execution

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

type stubMeterProvider struct {
	msg    llm.Message
	reason string
	usage  llm.Usage
	err    error
	events []llm.StreamEvent
}

func (s stubMeterProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return s.msg, s.reason, s.usage, s.err
}

func (s stubMeterProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		for _, ev := range s.events {
			if !yield(ev, nil) {
				return
			}
		}
		if s.err != nil {
			yield(llm.StreamEvent{}, s.err)
		}
	}
}

func TestEstimateTextTokensAndRequestInputTokens(t *testing.T) {
	if got := estimateTextTokens(""); got != 0 {
		t.Fatalf("empty text = %d, want 0", got)
	}
	// 8 ASCII chars -> (8+3)/4 = 2
	if got := estimateTextTokens("abcdefgh"); got != 2 {
		t.Fatalf("ascii text = %d, want 2", got)
	}
	// 4 CJK chars -> (4*3+1)/2 = 6 (much lower than 12 raw UTF-8 bytes)
	if got := estimateTextTokens("连续研究"); got != 6 {
		t.Fatalf("cjk text = %d, want 6", got)
	}
	// Mixed: 4 ASCII ("test") -> 1, 2 CJK ("中文") -> 3 => 4
	if got := estimateTextTokens("test中文"); got != 4 {
		t.Fatalf("mixed text = %d, want 4", got)
	}
	if got := estimateRequestInputTokens([]byte(`{"msg":"abcdefgh"}`)); got <= 64 {
		t.Fatalf("request input tokens = %d, want > 64", got)
	}
}

func TestEstimateMessageOutputTokens(t *testing.T) {
	empty := llm.Message{Role: "assistant"}
	if got := estimateMessageOutputTokens(empty); got != 1 {
		t.Fatalf("empty message tokens = %d, want 1", got)
	}
	msg := llm.Message{
		Role: "assistant",
		Content: []llm.ContentBlock{
			llm.TextBlock("hello world"),
			{Type: llm.BlockThinking, Thinking: "思考过程"},
			{Type: llm.BlockToolUse, Name: "lookup", Input: json.RawMessage(`{"q":"test"}`)},
		},
	}
	if got := estimateMessageOutputTokens(msg); got < 10 {
		t.Fatalf("rich message tokens = %d, want >= 10", got)
	}
}

func TestMeteredMemberPassthroughWithoutMeter(t *testing.T) {
	wantErr := errors.New("boom")
	m := meteredMember{Provider: stubMeterProvider{
		msg:    llm.Message{Role: "assistant", Content: []llm.ContentBlock{llm.TextBlock("ok")}},
		reason: "end_turn",
		usage:  llm.Usage{OutputTokens: 5},
	}}
	msg, reason, u, err := m.Complete(context.Background(), llm.CompletionRequest{})
	if err != nil || reason != "end_turn" || u.OutputTokens != 5 || msg.Text() != "ok" {
		t.Fatalf("unexpected complete result: %+v %q %+v %v", msg, reason, u, err)
	}
	mErr := meteredMember{Provider: stubMeterProvider{err: wantErr}}
	if _, _, _, err := mErr.Complete(context.Background(), llm.CompletionRequest{}); !errors.Is(err, wantErr) {
		t.Fatalf("expected %v, got %v", wantErr, err)
	}
}
