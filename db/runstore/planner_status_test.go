package runstore

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPlannerSideStatus(t *testing.T) {
	ctx, store, projectID, _ := m2Store(t)
	create := func() int64 {
		exp, err := store.CreateExploration(ctx, projectID, nil, "test", "test", 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		return exp.ID
	}
	id := create()
	approval := func(expID int64, tool string) {
		_, err := store.CreateApprovalRequest(ctx, &ApprovalRequest{
			ProjectID: &projectID, ExplorationID: &expID, Tool: tool,
			Input: json.RawMessage(`{"path":"example.txt"}`), Reason: "review changes",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	approval(create(), "OtherTask")
	approval(id, "Write")
	data, err := store.PlannerSideStatus(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(data, "OtherTask") || strings.Contains(data, "example.txt") || !strings.Contains(data, "Write") || !strings.Contains(data, "review changes") {
		t.Fatal(data)
	}
	if _, err := store.pool.ExecContext(ctx, "UPDATE public.approval_requests SET status='denied', decided_at=now() WHERE exploration_id=$1", id); err != nil {
		t.Fatal(err)
	}
	data, err = store.PlannerSideStatus(ctx, id)
	if err != nil || strings.Contains(data, "example.txt") || strings.Contains(data, "OtherTask") {
		t.Fatalf("after decision: %s %v", data, err)
	}
}
