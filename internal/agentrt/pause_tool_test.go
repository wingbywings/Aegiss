package agentrt

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestPauseForOperatorTool(t *testing.T) {
	var called string
	ts := NewToolSet(nil, "planner")
	ts.SetPauseTask(func(reason string) error {
		called = reason
		return nil
	})
	tools := ts.PlannerTools()
	var found bool
	for _, tool := range tools {
		if tool.Name() != "pause_for_operator" {
			continue
		}
		found = true
		res, err := tool.Call(context.Background(), json.RawMessage(`{"reason":"s2 blocked by HTTP 429"}`), nil)
		if err != nil || res.IsError {
			t.Fatalf("pause_for_operator failed: err=%v res=%+v", err, res)
		}
	}
	if !found {
		t.Fatal("pause_for_operator tool missing from PlannerTools")
	}
	if !ts.PausedForOperator || ts.PauseReason != "s2 blocked by HTTP 429" || called != "s2 blocked by HTTP 429" {
		t.Fatalf("unexpected pause state: paused=%v reason=%q called=%q", ts.PausedForOperator, ts.PauseReason, called)
	}
}

func TestPlannerPromptRequiresLiveRecheckAfterResume(t *testing.T) {
	for _, want := range []string{
		"pause_for_operator",
		"resume or server-restart",
		"unchanged research_context",
		"live re-check",
		"prove_goal",
	} {
		if !strings.Contains(plannerDefaultPrompt, want) {
			t.Fatalf("plannerDefaultPrompt missing %q", want)
		}
	}
}
