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

func TestP15LibraryFailures(t *testing.T) {
	var failures libraryFailures
	for _, args := range []string{`{"id":1,"source_task":2}`, `{"id":2,"source_task":2}`, `{"id":3,"source_task":2}`} {
		failures.observe(db.Activity{Tool: "domain_library", ToolUseID: "one", Kind: "tool_use", Detail: args})
		if n, _ := failures.observe(db.Activity{Tool: "domain_library", ToolUseID: "one", Kind: "tool_result", IsError: true, Summary: "library_invalid_arguments"}); n != 1 {
			t.Fatal("distinct lookups", n)
		}
	}
	a := db.Activity{Kind: "tool_result", Tool: "domain_library", IsError: true, Summary: "library_report_unavailable: source_task=2"}
	if reportAccessDenied(a) {
		t.Fatal("library failure counted against sandbox")
	}
	for i := 1; i <= 3; i++ {
		if n, why := failures.observe(a); n != i || why != a.Summary {
			t.Fatal(n, why)
		}
	}
	a.IsError = false
	failures.observe(a)
	a.IsError = true
	if n, _ := failures.observe(a); n != 1 {
		t.Fatal("stale failure", n)
	}
	if !reportAccessDenied(db.Activity{Kind: "tool_result", Tool: "Read", IsError: true, Summary: "outside task workspace"}) {
		t.Fatal("sandbox guard disabled")
	}
}
