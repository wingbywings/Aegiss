package runtimeapi

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func TestWaitCancelledRuntime(t *testing.T) {
	t.Run("waits for cancelled runtime cleanup", func(t *testing.T) {
		le := NewLiveEngine(nil, execution.Engine{}, nil)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		done := make(chan struct{})
		rt := &expRuntime{ctx: ctx, cancel: cancel, done: done}
		le.runtimes[42] = rt

		go func() {
			time.Sleep(20 * time.Millisecond)
			le.mu.Lock()
			delete(le.runtimes, 42)
			le.mu.Unlock()
			close(done)
		}()

		if err := le.waitCancelledRuntime(t.Context(), 42, false); err != nil {
			t.Fatalf("waitCancelledRuntime failed: %v", err)
		}
		if _, exists := le.runtimes[42]; exists {
			t.Fatal("expected runtime entry to be cleaned up")
		}
	})

	t.Run("respects caller cancellation while draining", func(t *testing.T) {
		le := NewLiveEngine(nil, execution.Engine{}, nil)
		rtCtx, rtCancel := context.WithCancel(t.Context())
		rtCancel()
		rt := &expRuntime{ctx: rtCtx, cancel: rtCancel, done: make(chan struct{})}
		le.runtimes[43] = rt

		waitCtx, waitCancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer waitCancel()
		err := le.waitCancelledRuntime(waitCtx, 43, false)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("forceCancel aborts lingering active runtime", func(t *testing.T) {
		le := NewLiveEngine(nil, execution.Engine{}, nil)
		rtCtx, rtCancel := context.WithCancel(t.Context())
		rt := &expRuntime{ctx: rtCtx, cancel: rtCancel, done: make(chan struct{})}
		rt.renewExec()
		rt.wg.Go(func() {
			<-rt.ctx.Done()
		})
		go func() {
			rt.wg.Wait()
			le.mu.Lock()
			delete(le.runtimes, 44)
			le.mu.Unlock()
			close(rt.done)
		}()
		le.runtimes[44] = rt

		if err := le.waitCancelledRuntime(t.Context(), 44, true); err != nil {
			t.Fatalf("waitCancelledRuntime(forceCancel=true) failed: %v", err)
		}
		if _, exists := le.runtimes[44]; exists {
			t.Fatal("expected forced runtime entry to be cleaned up")
		}
	})
}

func TestIsHeartbeatOnly(t *testing.T) {
	if isHeartbeatOnly(nil) {
		t.Fatal("empty batch should not be heartbeat-only")
	}
	if !isHeartbeatOnly([]agentrt.TriggerEvent{{Kind: "heartbeat"}}) {
		t.Fatal("single heartbeat should be heartbeat-only")
	}
	if !isHeartbeatOnly([]agentrt.TriggerEvent{{Kind: "heartbeat"}, {Kind: "heartbeat"}}) {
		t.Fatal("multiple heartbeats should be heartbeat-only")
	}
	if isHeartbeatOnly([]agentrt.TriggerEvent{{Kind: "heartbeat"}, {Kind: "hint"}}) {
		t.Fatal("mixed trigger batch must not be heartbeat-only")
	}
	if isHeartbeatOnly([]agentrt.TriggerEvent{{Kind: "restart"}}) {
		t.Fatal("restart event must not be heartbeat-only")
	}
}
