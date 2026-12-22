package runtimeapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func m4Check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Exercise the public wire protocol including token scopes, visibility and
// control policy. Do not use the internal expert tool as a shortcut.
func TestM4MCPClient(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	m4Check(t, s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "MCP", "mcp")
	m4Check(t, err)
	visible := true
	if !p.MCPVisible {
		p, err = s.UpdateProject(ctx, p.ID, p.Revision, nil, &visible)
		m4Check(t, err)
	}
	_, key, err := s.CreateAPIToken(ctx, &p.ID, "operator", []string{db.APIScopeRunCreate, db.APIScopeRunCtrl}, 2, nil)
	m4Check(t, err)
	_, read, err := s.CreateAPIToken(ctx, &p.ID, "observer", []string{db.APIScopeRead}, 2, nil)
	m4Check(t, err)
	eng := execution.Engine{Store: s, DataDir: t.TempDir()}
	live := NewLiveEngine(s, eng, nil)
	defer live.Shutdown()
	srv := httptest.NewServer(NewAegissHandler(eng, "test", nil, ResourceBindings{Live: live, AppCtx: ctx}))
	defer srv.Close()
	type obj = map[string]any
	call := func(token, name string, args obj, want bool) string {
		t.Helper()
		method, params := "tools/call", obj{"name": name, "arguments": args}
		if name == "tools/list" || name == "initialize" {
			method, params = name, obj{}
		}
		input, _ := json.Marshal(obj{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		req, err := http.NewRequestWithContext(ctx, "POST", srv.URL+"/api/v1/mcp", bytes.NewReader(input))
		m4Check(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res, err := srv.Client().Do(req)
		m4Check(t, err)
		defer res.Body.Close()
		var out struct {
			Error  json.RawMessage
			Result json.RawMessage
		}
		m4Check(t, json.NewDecoder(res.Body).Decode(&out))
		var result struct {
			IsError bool
			Content []struct{ Text string }
		}
		if len(out.Result) > 0 {
			m4Check(t, json.Unmarshal(out.Result, &result))
		}
		ok := res.StatusCode == 200 && len(out.Error) == 0 && !result.IsError && len(out.Result) > 0
		if ok != want {
			t.Fatalf("%s HTTP %d: %s %s", name, res.StatusCode, out.Error, out.Result)
		}
		if len(result.Content) > 0 {
			return result.Content[0].Text
		}
		return string(out.Result)
	}
	call(key, "initialize", nil, true)
	if tools := call(read, "tools/list", nil, true); !strings.Contains(tools, "get_task") || strings.Contains(tools, "spawn_task") {
		t.Fatal(tools)
	}
	in := obj{"goal": "Compare fixture prices", "auto_start": false, "max_workers": 1}
	call(read, "spawn_task", in, false)
	raw := call(key, "spawn_task", in, true)
	var task struct {
		ID     int64 `json:"task_id"`
		Status string
	}
	m4Check(t, json.Unmarshal([]byte(raw), &task))
	if task.ID == 0 || task.Status != "paused" {
		t.Fatal(raw)
	}
	args := obj{"task_id": task.ID}
	call(read, "get_task", args, true)
	call(read, "get_task_graph", args, true)
	call(read, "resume_task", args, false)
	call(key, "get_task", obj{"project_id": "999999", "task_id": task.ID}, false)
	pol, err := s.GetControlPolicy(ctx, p.ID)
	m4Check(t, err)
	pol.Resume = "deny"
	pol, err = s.UpdateControlPolicy(ctx, p.ID, pol)
	m4Check(t, err)
	call(key, "resume_task", args, false)
	pol.Resume = "allow"
	pol.Cancel = "allow"
	pol.Pause = "allow"
	_, err = s.UpdateControlPolicy(ctx, p.ID, pol)
	m4Check(t, err)
	call(key, "resume_task", args, true)
	call(key, "add_task_hint", obj{"task_id": task.ID, "summary": "Include currency"}, true)
	if data := call(read, "get_task_graph", args, true); !strings.Contains(data, "Include currency") {
		t.Fatal(data)
	}
	call(key, "pause_task", args, true)
	call(key, "cancel_task", args, true)
	if data := call(read, "get_task", args, true); !strings.Contains(data, "cancelled") {
		t.Fatal(data)
	}
	visible = false
	_, err = s.UpdateProject(ctx, p.ID, p.Revision, nil, &visible)
	m4Check(t, err)
	call(read, "get_task", args, false)
}
