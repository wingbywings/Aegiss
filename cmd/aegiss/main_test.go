package main

import (
	"context"
	"errors"
	"testing"

	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
	runtimeapi "github.com/wingbywings/Aegiss/server/runtime"
)

func TestShutdownContextPreservesNamedCause(t *testing.T) {
	signalCtx, signalCancel := context.WithCancel(context.Background())
	ctx, shutdown := shutdownContext(signalCtx)
	defer shutdown(nil)
	signalCancel()
	<-ctx.Done()
	if !errors.Is(context.Cause(ctx), errShutdown) {
		t.Fatalf("cause = %v, want shutdown", context.Cause(ctx))
	}
}

func TestRuntimeManagerClosePreservesServerShutdownCause(t *testing.T) {
	liveCtx, stopLive := context.WithCancelCause(context.Background())
	childCtx, cancelChild := context.WithCancelCause(liveCtx)
	defer cancelChild(nil)

	m := &runtimeManager{
		live:     runtimeapi.NewLiveEngine(nil, execution.Engine{}, nil),
		liveCtx:  liveCtx,
		stopLive: stopLive,
	}
	auditDone := make(chan struct{})
	m.auditWG.Go(func() {
		<-m.liveCtx.Done()
		close(auditDone)
	})

	m.close()

	select {
	case <-auditDone:
	default:
		t.Fatal("expected auditWG goroutine to finish before close returned")
	}
	if got := context.Cause(m.liveCtx); !errors.Is(got, agentrt.AbortServerShutdown) {
		t.Fatalf("liveCtx cause = %v, want %v", got, agentrt.AbortServerShutdown)
	}
	code, _, _, ok := agentrt.AbortReason(childCtx)
	if !ok || code != "server_shutdown" {
		t.Fatalf("childCtx AbortReason = (ok=%v, code=%q), want (true, \"server_shutdown\")", ok, code)
	}
}
