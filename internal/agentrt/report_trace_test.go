package agentrt

import (
	"encoding/json"
	"strings"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestTraceTailAndCursor(t *testing.T) {
	ctx := t.Context()
	g := newMemGraphStore("", "任务#2的报告")
	id, err := g.AddNode(ctx, "intent", map[string]any{"summary": "inspect report"}, 0, "running", "planner")
	if err != nil {
		t.Fatal(err)
	}
	for i := int64(1); i <= 132; i++ {
		a := db.Activity{ID: i, NodeID: &id, Kind: "tool_result", Summary: "search"}
		switch i {
		case 111:
			a.Summary = "EXISTS: /explorations/2/report.md"
		case 112:
			a.IsError = true
			a.Tool = "Read"
			a.Summary = "outside task workspace"
		case 131:
			a.Kind = "result"
			a.Summary = "blocked"
			a.Detail = "report exists but access denied"
		case 132:
			a.Kind = "usage"
		}
		g.activities = append(g.activities, a)
	}
	ts := NewToolSet(g, "planner")
	args, _ := json.Marshal(map[string]any{"intent_id": id})
	res, err := ts.getWorkerTraceTool().Call(ctx, args, nil)
	if err != nil || res.IsError || !strings.Contains(res.Flatten(), "EXISTS:") {
		t.Fatal(res.Flatten(), err)
	}
	var page struct {
		Steps []db.Activity `json:"steps"`
		Next  int64         `json:"next_before"`
	}
	if err := json.Unmarshal([]byte(res.Flatten()), &page); err != nil || len(page.Steps) != 40 || page.Next != 92 || page.Steps[39].ID != 131 {
		t.Fatal(page, err)
	}
	g.activities = append(g.activities, db.Activity{ID: 133, Kind: "tool_result", NodeID: &id, Summary: "latest"})
	older, _ := json.Marshal(map[string]any{"intent_id": id, "before": page.Next, "limit": 10})
	res, err = ts.getWorkerTraceTool().Call(ctx, older, nil)
	if err != nil || json.Unmarshal([]byte(res.Flatten()), &page) != nil || len(page.Steps) != 10 || page.Steps[0].ID != 82 || page.Steps[9].ID != 91 {
		t.Fatal(res.Flatten(), err)
	}
	res, err = ts.getWorkerOutputTool().Call(ctx, args, nil)
	if err != nil || !strings.Contains(res.Flatten(), "report exists but access denied") || !strings.Contains(res.Flatten(), "outside task workspace") {
		t.Fatal(res.Flatten(), err)
	}
	res, err = ts.listWorkerTracesTool().Call(ctx, args, nil)
	if err != nil || !strings.Contains(res.Flatten(), "latest") || !strings.Contains(res.Flatten(), "132") {
		t.Fatal(res.Flatten(), err)
	}
	if !reportAccessDenied(g.activities[111]) || reportAccessDenied(g.activities[110]) {
		t.Fatal("wrong denial classification")
	}
}
