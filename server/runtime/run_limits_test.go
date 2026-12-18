package runtimeapi

import (
	"testing"
	"time"
)

func TestTaskRunLimits(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		plannerTurns, plannerSecs string
		workerTurns, workerSecs   string
		wantPlanner, wantWorker   int
		plannerTime, workerTime   time.Duration
	}{
		{"defaults", "", "", "", "", 0, 0, 0, 20 * time.Minute},
		{"unlimited", "0", "0", "0", "0", 0, 0, 0, 0},
		{"overrides", " 16 ", "300", "24", " 600 ", 16, 24, 5 * time.Minute, 10 * time.Minute},
		{"invalid", "-1", "bad", "bad", "-1", 0, 0, 0, 20 * time.Minute},
		{"overflow", "", "9223372037", "", "9223372037", 0, 0, 0, 20 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AEGISS_PLANNER_MAX_TURNS", tc.plannerTurns)
			t.Setenv("AEGISS_PLANNER_MAX_DURATION_S", tc.plannerSecs)
			t.Setenv("AEGISS_WORKER_MAX_TURNS", tc.workerTurns)
			t.Setenv("AEGISS_WORKER_MAX_DURATION_S", tc.workerSecs)
			if turns, d := plannerRunLimits(); turns != tc.wantPlanner || d != tc.plannerTime {
				t.Errorf("planner limits = (%d, %v), want (%d, %v)", turns, d, tc.wantPlanner, tc.plannerTime)
			}
			if turns, d := workerRunLimits(); turns != tc.wantWorker || d != tc.workerTime {
				t.Errorf("worker limits = (%d, %v), want (%d, %v)", turns, d, tc.wantWorker, tc.workerTime)
			}
		})
	}
}

func TestHeartbeatIgnoresLegacyOverride(t *testing.T) {
	t.Setenv("AEGISS_PLANNER_HEARTBEAT_S", "3600")
	if plannerHeartbeat != 10*time.Minute {
		t.Fatalf("heartbeat = %v", plannerHeartbeat)
	}
}
