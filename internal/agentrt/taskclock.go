package agentrt

import (
	"context"
	"time"
)

// TaskClock carries a task's absolute deadline into a worker/planner run so the
// run can clamp its own wall-clock budget to remaining time.
type TaskClock struct {
	DeadlineUnix int64
	Final        bool
}

type taskClockKey struct{}

// WithTaskClock attaches a TaskClock to ctx.
func WithTaskClock(ctx context.Context, tc TaskClock) context.Context {
	return context.WithValue(ctx, taskClockKey{}, tc)
}

// TaskClockFrom reads the attached TaskClock (zero value if absent).
func TaskClockFrom(ctx context.Context) TaskClock {
	if ctx == nil {
		return TaskClock{}
	}
	if v, ok := ctx.Value(taskClockKey{}).(TaskClock); ok {
		return v
	}
	return TaskClock{}
}

func clampMaxDuration(deadlineUnix int64, ownBudget time.Duration) (eff time.Duration, clamped bool) {
	if deadlineUnix <= 0 {
		return ownBudget, false
	}
	remaining := time.Until(time.Unix(deadlineUnix, 0))
	if remaining < time.Second {
		remaining = time.Second
	}
	clamped = ownBudget <= 0 || remaining <= ownBudget
	eff = remaining
	if ownBudget > 0 && ownBudget < remaining {
		eff = ownBudget
	}
	return eff, clamped
}
