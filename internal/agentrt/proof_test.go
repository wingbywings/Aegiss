package agentrt

import (
	"context"
	"encoding/json"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestPlannerRequiresEvidenceForEveryGoal(t *testing.T) {
	ctx := context.Background()
	gs := newMemGraphStore("", "Verify two documents")
	ts := NewToolSet(gs, "planner")
	for _, tool := range ts.PlannerTools() {
		if tool.Name() == "mark_task_done" || tool.Name() == "update_goal" {
			t.Fatalf("unsafe completion tool: %s", tool.Name())
		}
	}
	if ok, err := allGoalsProved(ctx, gs); ok || err != nil {
		t.Fatal("empty graph must remain open")
	}
	gs.nodes = []*db.ExplorationNode{
		{ID: 1, Kind: "fact", State: "origin", Payload: json.RawMessage(`{}`)},
		{ID: 2, Kind: "goal", State: "open"},
		{ID: 3, Kind: "goal", State: "open"},
		{ID: 4, Kind: "fact", State: "confirmed", Payload: json.RawMessage(`{"confidence":"observed","evidence":"path:42"}`)},
		{ID: 5, Kind: "fact", State: "confirmed", Payload: json.RawMessage(`{"confidence":"inferred"}`)},
		{ID: 6, Kind: "intent", State: "done"},
	}
	gs.edges = []db.ExplorationEdge{{SrcID: 6, DstID: 4, Rel: db.RelYields}}
	prove := func(id int64, facts []int64, summary string) bool {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"goal_id": id, "fact_ids": facts, "summary": summary})
		res, err := ts.proveGoalTool().Call(ctx, body, nil)
		if err != nil {
			t.Fatal(err)
		}
		return !res.IsError
	}
	for _, id := range []int64{1, 2, 5, 6, 123456} {
		if prove(2, []int64{4, id}, "invalid") || len(gs.edges) != 1 || gs.nodes[1].State != "open" {
			t.Fatalf("accepted invalid fact %d", id)
		}
	}
	if prove(4, []int64{4}, "invalid") || prove(2, []int64{4}, " ") {
		t.Fatal("accepted invalid proof")
	}
	if !prove(2, []int64{4, 4}, "first") || ts.GoalMet || len(gs.edges) != 2 {
		t.Fatal("one proof cannot finish both goals")
	}
	gs.nodes[2].State = "met"
	if ok, _ := allGoalsProved(ctx, gs); ok {
		t.Fatal("unproven historical goal bypassed verification")
	}
	if !prove(3, []int64{4}, "second") || !ts.GoalMet {
		t.Fatal("last proof should complete the task")
	}
	result, err := ts.createGoalTool().Call(ctx, json.RawMessage(`{"summary":"additional deliverable"}`), nil)
	if err != nil || result.IsError || ts.GoalMet {
		t.Fatal("additional goal must invalidate earlier completion")
	}
	final := WithTaskClock(ctx, TaskClock{Final: true})
	result, err = ts.createIntentTool().Call(final, json.RawMessage(`{"summary":"late work"}`), nil)
	if err != nil || !result.IsError {
		t.Fatal("dispatched after deadline")
	}
}

func TestWorkerEvidenceAndReview(t *testing.T) {
	ctx := t.Context()
	gs := newMemGraphStore("", "review")
	goal, _ := gs.AddNode(ctx, "goal", map[string]any{}, 0, "open", "planner")
	intent, _ := gs.AddNode(ctx, "intent", map[string]any{}, 0, "running", "planner")
	w := NewToolSet(gs, "work#1")
	w.SetOwnerNode(intent)
	record := func(in string) bool {
		r, err := w.recordFactTool().Call(ctx, json.RawMessage(in), nil)
		return err == nil && !r.IsError
	}
	for _, input := range []string{`{"summary":"no evidence"}`, `{"summary":"other","intent_id":99,"evidence":"log"}`, `{"summary":"spoofed","evidence":"log","review_result":"passed"}`} {
		if record(input) {
			t.Fatal(input)
		}
	}
	if !record(`{"summary":"done","evidence":"patch and log"}`) {
		t.Fatal("evidence rejected")
	}
	gs.nodes[1].State = "done"
	original := gs.nodes[2].ID
	planner := NewToolSet(gs, "planner")
	body, _ := json.Marshal(map[string]any{"summary": "review", "parent_id": goal, "review_of": original})
	r, err := planner.createIntentTool().Call(ctx, body, nil)
	if err != nil || r.IsError {
		t.Fatal(r, err)
	}
	review := gs.nodes[3]
	w.SetOwnerNode(review.ID)
	if !record(`{"summary":"rechecked","evidence":"replay.log","review_result":"passed"}`) {
		t.Fatal("review rejected")
	}
	review.State = "done"
	if err := gs.ProveGoal(ctx, goal, []int64{original, gs.nodes[4].ID}, "rechecked"); err != nil {
		t.Fatal(err)
	}
}
