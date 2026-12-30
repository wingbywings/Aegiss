package runtimeapi

import (
	"context"
	"github.com/Autumn-27/norma/harness"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"testing"
)

func TestWorkerTerminalStates(t *testing.T) {
	for _, tc := range []struct {
		reason harness.TerminalReason
		err    error
		state  string
	}{
		{harness.ReasonMaxTurns, nil, db.StateIntentExhausted},
		{harness.ReasonTimeout, context.DeadlineExceeded, db.StateIntentExhausted},
		{harness.ReasonTimeout, nil, db.StateIntentExhausted},
		{harness.ReasonModelError, nil, db.StateIntentBlocked},
		{harness.ReasonCompleted, nil, db.StateIntentDone},
		{harness.ReasonCompleted, context.Canceled, db.StateIntentBlocked},
	} {
		state, event, _ := workerOutcome(tc.reason, tc.err, "summary")
		if state != tc.state || event != state {
			t.Errorf("%s: state %q event %q", tc.reason, state, event)
		}
	}
	for cause, want := range map[error]string{
		agentrt.AbortCascadePause: "open", agentrt.AbortPeriodPause: "open", agentrt.AbortOperatorRequest: "open",
		agentrt.AbortTaskTimeout: "exhausted", agentrt.AbortWorkPaused: "paused", agentrt.AbortUserPause: "open", agentrt.AbortServerShutdown: "open", agentrt.AbortPlannerKill: "stopped",
	} {
		if got := cancelledIntentState(cause); got != want {
			t.Errorf("%v got %q", cause, got)
		}
	}
}
