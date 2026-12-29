package runtimeapi

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestWorkbenchScheduleHTTP(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "Scheduling", "scheduling")
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.CreateExploration(ctx, p.ID, nil, "", "test", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateExploration(ctx, p.ID, nil, "", "unrelated", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	api := &aegissAPI{store: s}
	request := func(root, id int64, action, body string, want int) []byte {
		method := "POST"
		if body == "" {
			method = "GET"
		}
		req := httptest.NewRequest(method, "/", bytes.NewBufferString(body))
		req.SetPathValue("project", itoa(p.ID))
		req.SetPathValue("key", "react:"+itoa(root))
		if id != 0 {
			req.SetPathValue("trigger", itoa(id))
			req.SetPathValue("action", action)
		}
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		api.taskAutomation(out, req)
		if out.Code != want {
			t.Fatalf("%d %s", out.Code, out.Body.String())
		}
		return out.Body.Bytes()
	}
	cfg := `{"kind":"schedule","interval":{"unit":"hours","every":2},"schedule":{"timezone":"UTC","misfire":"latest","window_minutes":60},"limits":{"workers":2,"concurrent":1,"calls":12,"minutes":60}}`
	var g db.TaskTrigger
	if err = json.Unmarshal(request(e.ID, 0, "", cfg, 200), &g); err != nil || g.Enabled || g.ID == 0 {
		t.Fatal(err, g)
	}
	request(e.ID, 0, "", cfg, 409)
	request(other.ID, g.ID, "resume", `{"revision":1}`, 404)
	request(e.ID, g.ID, "resume", `{"revision":1}`, 200)
	request(e.ID, g.ID, "pause", `{"revision":1}`, 409)
	due, err := s.DueTaskTriggers(ctx, time.Now().Add(3*time.Hour))
	if err != nil || len(due) != 1 {
		t.Fatal(due, err)
	}
	request(e.ID, g.ID, "pause", `{"revision":2}`, 200)
	due, err = s.DueTaskTriggers(ctx, time.Now().Add(3*time.Hour))
	if err != nil || len(due) != 0 {
		t.Fatal(due, err)
	}
	if raw := request(e.ID, 0, "", "", 200); !bytes.Contains(raw, []byte(`"enabled":false`)) {
		t.Fatal(string(raw))
	}
}
