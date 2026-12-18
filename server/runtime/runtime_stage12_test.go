package runtimeapi

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func TestIsThinkingOnlyTurnAndSteerHookRetry(t *testing.T) {
	if IsThinkingOnlyTurn(nil) {
		t.Fatal("empty slice should be false")
	}
	thinkingMsg := llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.ContentBlock{{Type: llm.BlockThinking, Thinking: "pondering..."}},
	}
	if !IsThinkingOnlyTurn([]llm.Message{thinkingMsg}) {
		t.Fatal("expected thinking-only assistant turn to be detected")
	}
	textMsg := llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.ContentBlock{{Type: llm.BlockThinking, Thinking: "x"}, llm.TextBlock("done")},
	}
	if IsThinkingOnlyTurn([]llm.Message{textMsg}) {
		t.Fatal("turn with visible text should not be thinking-only")
	}

	h := &steerHook{}
	for i := 0; i < defaultThinkingRetries; i++ {
		prevent, inject, reason := h.Stop(t.Context(), []llm.Message{thinkingMsg})
		if prevent || len(inject) != 1 || reason != "" {
			t.Fatalf("attempt %d: expected one nudge, got prevent=%v inject=%v reason=%q", i, prevent, inject, reason)
		}
	}
	if prevent, inject, _ := h.Stop(t.Context(), []llm.Message{thinkingMsg}); prevent || len(inject) != 0 {
		t.Fatal("expected thinking-only retry to stop after the limit")
	}

	// Exercise Norma's real hook contract, including its consecutive-nudge guard.
	calls := 0
	in := harness.QueryInput{Messages: []llm.Message{llm.UserText("plan")}, NonStreaming: true,
		Hooks: &steerHook{}}
	deps := harness.QueryDeps{CallModelSync: func(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
		calls++
		return thinkingMsg, "end_turn", llm.Usage{}, nil
	}}
	var terminal *harness.Terminal
	for ev, err := range harness.Query(t.Context(), in, deps) {
		if err != nil {
			t.Fatal(err)
		}
		if ev.Terminal != nil {
			terminal = ev.Terminal
		}
	}
	if calls != 2 || terminal == nil || terminal.Reason != harness.ReasonCompleted {
		t.Fatalf("got %d calls and terminal %+v", calls, terminal)
	}
}

func TestLiveEngineAsyncConversationAndMainAgentControl(t *testing.T) {
	le := NewLiveEngine(nil, execution.Engine{}, nil)
	defer le.Shutdown()

	started := make(chan struct{})
	canceled := atomic.Bool{}
	ok := le.StartConversationTurn(context.Background(), 42, func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		canceled.Store(true)
	})
	if !ok {
		t.Fatal("expected first StartConversationTurn to succeed")
	}
	<-started
	if !le.IsConversationRunning(42) {
		t.Fatal("expected conversation 42 to report running")
	}
	if le.StartConversationTurn(context.Background(), 42, func(context.Context) {}) {
		t.Fatal("expected concurrent StartConversationTurn on same convID to return false (409 busy)")
	}
	if !le.StopConversation(42) {
		t.Fatal("expected StopConversation to cancel active run")
	}
	deadline := time.Now().Add(2 * time.Second)
	for le.IsConversationRunning(42) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if le.IsConversationRunning(42) || !canceled.Load() {
		t.Fatal("expected conversation turn to exit cleanly after StopConversation")
	}

	mStarted := make(chan struct{})
	if !le.StartMainAgentTurn(context.Background(), 9, func(ctx context.Context) {
		close(mStarted)
		<-ctx.Done()
	}) {
		t.Fatal("expected StartMainAgentTurn to succeed")
	}
	<-mStarted
	if le.StartMainAgentTurn(context.Background(), 9, func(context.Context) {}) {
		t.Fatal("expected concurrent MainAgent turn to return false")
	}
	if !le.StopMainAgent(9) {
		t.Fatal("expected StopMainAgent to cancel active turn")
	}
	le.mainWG.Wait()
	if le.IsMainAgentRunning(9) {
		t.Fatal("expected MainAgent to be idle after wait")
	}
}

func TestBroadcasterStatusAndGlobalEvents(t *testing.T) {
	bc := NewBroadcaster()
	stCh, unsubSt := bc.SubscribeStatus(expStreamKey(5))
	defer unsubSt()
	glCh, unsubGl := bc.SubscribeGlobal()
	defer unsubGl()

	bc.PublishStatus(expStreamKey(5), StreamStatus{Status: "achieved", Summary: "all done"})
	bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: 5, Status: "achieved"})

	select {
	case st := <-stCh:
		if st.Status != "achieved" || st.Summary != "all done" {
			t.Fatalf("unexpected status event: %+v", st)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for status event")
	}
	select {
	case gl := <-glCh:
		if gl.Type != "exploration_status" || gl.ExplorationID != 5 {
			t.Fatalf("unexpected global event: %+v", gl)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for global event")
	}
	_ = db.Activity{}
}
