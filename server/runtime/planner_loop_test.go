package runtimeapi

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func TestPlannerWaitsForEventsOrFullIdleInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		wake := make(chan agentrt.TriggerEvent, 4)
		wake <- agentrt.TriggerEvent{Kind: "start"}
		time.AfterFunc(700*time.Millisecond, func() {
			wake <- agentrt.TriggerEvent{Kind: "done"}
		})
		start := time.Now()
		got := waitPlannerBatch(ctx, wake, plannerHeartbeat)
		if len(got) != 2 || got[1].Kind != "done" || time.Since(start) != 800*time.Millisecond {
			t.Fatalf("burst not merged into one fixed window: %v after %v", got, time.Since(start))
		}

		// A long round must not consume any of the next idle interval.
		time.Sleep(15 * time.Minute)
		end := time.Now()
		got = waitPlannerBatch(ctx, wake, plannerHeartbeat)
		if len(got) != 1 || got[0].Kind != "heartbeat" || time.Since(end) != 10*time.Minute+plannerDebounce {
			t.Fatalf("unexpected idle wake: %v after %v", got, time.Since(end))
		}

		time.AfterFunc(time.Minute, func() { wake <- agentrt.TriggerEvent{Kind: "goal"} })
		end = time.Now()
		got = waitPlannerBatch(ctx, wake, plannerHeartbeat)
		if len(got) != 1 || got[0].Kind != "goal" || time.Since(end) != time.Minute+plannerDebounce {
			t.Fatalf("goal did not wake early: %v after %v", got, time.Since(end))
		}
		wake <- agentrt.TriggerEvent{Kind: "resume"}
		time.AfterFunc(time.Millisecond, cancel)
		if got := waitPlannerBatch(ctx, wake, plannerHeartbeat); got != nil {
			t.Fatalf("cancelled batch: %v", got)
		}
	})
}

func TestPlannerPhaseSnapshot(t *testing.T) {
	le := NewLiveEngine(nil, execution.Engine{}, nil)
	defer le.Shutdown()
	rt := &expRuntime{}
	le.runtimes[5] = rt
	defer delete(le.runtimes, 5)
	if le.PlannerPhase(5) != "waiting" || le.PlannerPhase(7) != "idle" {
		t.Fatal("inactive planner reported as running")
	}
	updates, unsub := le.bc.SubscribeStatus(expStreamKey(5))
	defer unsub()
	for _, phase := range []string{"decomposing", "planning", "verifying", "waiting", "finalizing"} {
		le.setPlannerPhase(rt, 5, phase)
		le.setPlannerPhase(rt, 5, phase)
		if got := le.PlannerPhase(5); got != phase || len(updates) != 1 {
			t.Fatalf("snapshot %s for %s, %d events", got, phase, len(updates))
		}
		<-updates
	}
	rt.paused = true
	if le.PlannerPhase(5) != "paused" {
		t.Fatal("paused task showed a spinning planner")
	}
}
