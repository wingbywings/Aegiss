package guard

import (
	"context"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

type stubInnerHook struct {
	block      bool
	blockMsg   string
	updated    []byte
	postCalls  int
	stopResult bool
}

func (s *stubInnerHook) PreToolUse(_ context.Context, _ string, _ []byte) (bool, string, []byte) {
	return s.block, s.blockMsg, s.updated
}

func (s *stubInnerHook) PostToolUse(_ context.Context, _ string, _, _ []byte, _ bool) {
	s.postCalls++
}

func (s *stubInnerHook) Stop(_ context.Context, _ []llm.Message) (bool, []string, string) {
	return s.stopResult, []string{"warn"}, "reason"
}

func TestHookPreToolUseAndAuditBounds(t *testing.T) {
	ctx := context.Background()

	// Inner hook block short-circuits
	innerBlock := &stubInnerHook{block: true, blockMsg: "denied by inner"}
	h1 := New(nil, innerBlock)
	blocked, msg, _ := h1.PreToolUse(ctx, "Bash", []byte(`{"command":"ls"}`))
	if !blocked || msg != "denied by inner" {
		t.Fatalf("expected inner block, got blocked=%v msg=%q", blocked, msg)
	}

	// Inner hook rewrite passes through when coordinator is nil
	rewritten := []byte(`{"command":"echo safe"}`)
	innerRewrite := &stubInnerHook{updated: rewritten}
	h2 := New(nil, innerRewrite)
	blocked, _, out := h2.PreToolUse(ctx, "Bash", []byte(`{"command":"echo old"}`))
	if blocked || string(out) != string(rewritten) {
		t.Fatalf("expected rewritten input, got blocked=%v out=%q", blocked, string(out))
	}

	// Audit retains at most 2000 entries and returns defensive copies
	for i := 0; i < 2050; i++ {
		h2.PreToolUse(ctx, "Read", []byte(`{"path":"a.txt"}`))
	}
	audit := h2.Audit()
	if len(audit) != 2000 {
		t.Fatalf("audit length = %d, want 2000", len(audit))
	}
	audit[0].Tool = "MUTATED"
	if h2.Audit()[0].Tool == "MUTATED" {
		t.Fatal("Audit() must return a defensive copy")
	}
}

func TestHookPostToolUseAndStop(t *testing.T) {
	ctx := context.Background()
	inner := &stubInnerHook{stopResult: true}
	h := New(nil, inner)

	h.PostToolUse(ctx, "Read", nil, []byte("403 forbidden"), true) // non-Bash ignored for attribution
	h.PostToolUse(ctx, "Bash", nil, []byte("ok"), false)
	h.PostToolUse(ctx, "Bash", nil, []byte("command failed"), true)
	h.PostToolUse(ctx, "Bash", nil, []byte("HTTP 429 rate limit"), true)

	if inner.postCalls != 4 {
		t.Fatalf("expected inner PostToolUse called 4 times, got %d", inner.postCalls)
	}
	att := h.Attributions()
	if att["ok"] != 1 || att["error"] != 1 || att["blocked"] != 1 {
		t.Fatalf("unexpected attributions: %+v", att)
	}
	att["ok"] = 999
	if h.Attributions()["ok"] != 1 {
		t.Fatal("Attributions() must return a defensive copy")
	}

	stop, warns, reason := h.Stop(ctx, nil)
	if !stop || len(warns) != 1 || reason != "reason" {
		t.Fatalf("unexpected Stop result: %v %v %q", stop, warns, reason)
	}
}
