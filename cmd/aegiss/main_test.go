package main

import (
	"context"
	"errors"
	"testing"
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
