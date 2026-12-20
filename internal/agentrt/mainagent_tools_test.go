package agentrt

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestMainAgentGraphMutationsRequireOpenTask(t *testing.T) {
	store := newMemGraphStore("brief", "original goal")
	ts := NewToolSet(store, "mainagent")
	ts.SetRequireOpen(func(context.Context) error {
		return errors.New("task is achieved; restart or resume it before revising goals, hints, or constraints")
	})
	res, err := ts.createGoalTool().Call(t.Context(), json.RawMessage(`{"summary":"new deliverable"}`), nil)
	if err != nil || !res.IsError || !strings.Contains(res.Flatten(), "restart") {
		t.Fatalf("create_goal on closed task: %v %s", err, res.Flatten())
	}
	res, err = ts.addHintTool().Call(t.Context(), json.RawMessage(`{"summary":"replan"}`), nil)
	if err != nil || !res.IsError {
		t.Fatalf("add_hint on closed task: %v %s", err, res.Flatten())
	}
}

func TestMainAgentToolsIncludeTraceInspection(t *testing.T) {
	names := map[string]bool{}
	for _, tool := range NewToolSet(nil, "mainagent").MainAgentTools() {
		names[tool.Name()] = true
	}
	for _, want := range []string{"graph_overview", "create_goal", "add_hint", "get_worker_trace", "list_worker_traces"} {
		if !names[want] {
			t.Fatalf("missing %s", want)
		}
	}
	if names["create_intent"] || names["prove_goal"] {
		t.Fatal("mainagent should not dispatch or prove goals")
	}
}
