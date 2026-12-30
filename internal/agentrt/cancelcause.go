package agentrt

import (
	"context"
	"errors"
	"fmt"
)

// AbortCause is a structured cancellation sentinel carrying an internal code,
// UI label, and operator-facing explanation.
type AbortCause struct {
	PauseID string
	Code    string
	Label   string
	Summary string
}

func (c *AbortCause) CancellationCode() string { return c.Code }
func (c *AbortCause) Error() string            { return c.Summary }

var (
	AbortCascadePause     = &AbortCause{Code: "cascade_pause", Label: "cascade_pause", Summary: "Task paused to review an unconfirmed operation."}
	AbortOperatorRequest  = &AbortCause{Code: "operator_input", Label: "operator_input", Summary: "Planner requested operator input."}
	AbortPeriodPause      = &AbortCause{Code: "period_pause", Label: "period_pause", Summary: "Task paused by the period budget controller."}
	AbortUserPause        = &AbortCause{Code: "user_pause", Label: "user_pause", Summary: "Task was paused by operator."}
	AbortUserCancel       = &AbortCause{Code: "user_cancel", Label: "user_cancel", Summary: "Task was cancelled by operator."}
	AbortTaskDeleted      = &AbortCause{Code: "task_deleted", Label: "task_deleted", Summary: "Task was deleted during execution."}
	AbortWorkPaused       = &AbortCause{Code: "work_paused", Label: "work_paused", Summary: "Intent execution was paused."}
	AbortWorkCancelled    = &AbortCause{Code: "work_cancelled", Label: "work_cancelled", Summary: "Intent execution was cancelled."}
	AbortOperatorKill     = &AbortCause{Code: "operator_kill", Label: "operator_kill", Summary: "Operator terminated this worker intent."}
	AbortPlannerKill      = &AbortCause{Code: "planner_kill", Label: "planner_kill", Summary: "Planner terminated this worker intent."}
	AbortWorkSlotDisabled = &AbortCause{Code: "slot_disabled", Label: "slot_disabled", Summary: "Worker slot was disabled."}
	AbortTaskTimeout      = &AbortCause{Code: "task_timeout", Label: "task_timeout", Summary: "Task reached its execution deadline."}
	AbortServerShutdown   = &AbortCause{Code: "server_shutdown", Label: "server_shutdown", Summary: "Server shutting down."}
)

// AbortReason extracts a structured AbortCause from ctx, if attached via
// context.WithCancelCause.
func AbortReason(ctx context.Context) (code, label, summary string, ok bool) {
	if ctx == nil {
		return "", "", "", false
	}
	cause := context.Cause(ctx)
	if cause == nil {
		return "", "", "", false
	}
	var ac *AbortCause
	if errors.As(cause, &ac) {
		return ac.Code, ac.Label, ac.Summary, true
	}
	return "canceled", "canceled", fmt.Sprintf("Execution canceled: %v", cause), true
}
