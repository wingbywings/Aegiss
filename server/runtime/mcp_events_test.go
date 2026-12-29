package runtimeapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestMCPEmitEventDualProtocolAndIsolation(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "hidden-domain", "hidden-domain")
	if err != nil {
		t.Fatal(err)
	}
	if p.MCPVisible {
		t.Fatal("expected new project MCP visibility to default to false")
	}
	ext, extToken, err := s.CreateExtension(ctx, p.ID, "agent-feed", "changes.v1")
	if err != nil {
		t.Fatal(err)
	}
	root, err := s.CreateExploration(ctx, p.ID, nil, "Watch", "handle events", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetExplorationStatus(ctx, root.ID, "cancelled", ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	sub, err := s.SaveTaskTrigger(ctx, p.ID, root.ID, db.TriggerConfig{
		Kind:        "event",
		ExtensionID: ext.ID,
		Topic:       ext.Topic,
		MinSeconds:  1,
		Limits:      db.ResearchLimits{Workers: 1, Concurrent: 1, Minutes: 5},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SwitchTaskTrigger(ctx, p.ID, sub.ID, sub.Revision, true, now); err != nil {
		t.Fatal(err)
	}
	_, mcpToken, err := s.CreateAPIToken(ctx, &p.ID, "control", []string{db.APIScopeRead, db.APIScopeWrite}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	envWrite := strings.Repeat("w", 40)

	a := &aegissAPI{
		store:   s,
		live:    &LiveEngine{extensionWake: make(chan struct{}, 1)},
		version: "test",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/mcp", a.mcp("", envWrite))

	rpc := func(bearer string, payload any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	// initialize & ping succeed even though project.MCPVisible is false.
	if w := rpc(extToken, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}}); w.Code != 200 || !strings.Contains(w.Body.String(), `"serverInfo"`) {
		t.Fatalf("initialize failed: %d %s", w.Code, w.Body.String())
	}
	if w := rpc(extToken, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "ping"}); w.Code != 200 {
		t.Fatalf("ping failed: %d %s", w.Code, w.Body.String())
	}

	// tools/list for ext token exposes ONLY emit_event.
	w := rpc(extToken, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/list"})
	if w.Code != 200 {
		t.Fatalf("ext tools/list failed: %d %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Result.Tools) != 1 || listResp.Result.Tools[0].Name != "emit_event" {
		t.Fatalf("expected only emit_event, got %s", w.Body.String())
	}

	// Calling other tools with ext token is denied.
	for _, forbidden := range []string{"list_projects", "list_tasks", "spawn_task"} {
		fw := rpc(extToken, map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": forbidden, "arguments": map[string]any{}}})
		if fw.Code != 200 || !strings.Contains(fw.Body.String(), "unknown or unauthorized tool") {
			t.Fatalf("expected %s denied, got %d %s", forbidden, fw.Code, fw.Body.String())
		}
	}

	// Unknown / smuggling arguments are rejected.
	for _, badArgs := range []map[string]any{
		{"event_id": "bad-1", "payload": map[string]any{}, "project_id": "1"},
		{"event_id": "bad-2", "payload": map[string]any{}, "extension_id": ext.ID},
		{"event_id": "bad-3", "payload": map[string]any{}, "topic": "other.v1"},
	} {
		bw := rpc(extToken, map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "emit_event", "arguments": badArgs}})
		body := bw.Body.String()
		if bw.Code != 200 || (!strings.Contains(body, `"error"`) && !strings.Contains(body, `"isError":true`)) {
			t.Fatalf("expected bad args rejected: %v -> %d %s", badArgs, bw.Code, body)
		}
	}

	// Valid emit_event with default timestamps succeeds, wakes engine, records event, enqueues fire.
	okDefault := rpc(extToken, map[string]any{
		"jsonrpc": "2.0", "id": 6, "method": "tools/call",
		"params": map[string]any{"name": "emit_event", "arguments": map[string]any{"event_id": "mcp-default-1", "payload": map[string]any{"k": "v"}}},
	})
	if okDefault.Code != 200 || !strings.Contains(okDefault.Body.String(), `"status":"accepted"`) || !strings.Contains(okDefault.Body.String(), `"isError":false`) {
		t.Fatalf("emit_event default failed: %d %s", okDefault.Code, okDefault.Body.String())
	}
	if len(a.live.extensionWake) != 1 {
		t.Fatal("expected extensionWake signal after emit_event")
	}

	// Explicit timestamps support idempotent replay and conflict detection.
	obs := now.Format(time.RFC3339)
	exp := now.Add(5 * time.Minute).Format(time.RFC3339)
	callExplicit := func(payload map[string]any) string {
		res := rpc(extToken, map[string]any{
			"jsonrpc": "2.0", "id": 7, "method": "tools/call",
			"params": map[string]any{
				"name": "emit_event",
				"arguments": map[string]any{
					"event_id":    "mcp-explicit-1",
					"topic":       ext.Topic,
					"observed_at": obs,
					"expires_at":  exp,
					"payload":     payload,
				},
			},
		})
		if res.Code != 200 {
			t.Fatalf("explicit emit HTTP %d: %s", res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	if body := callExplicit(map[string]any{"n": 1}); !strings.Contains(body, `"status":"accepted"`) {
		t.Fatalf("expected accepted, got %s", body)
	}
	if body := callExplicit(map[string]any{"n": 1}); !strings.Contains(body, `"replay":true`) || !strings.Contains(body, `"status":"replay"`) {
		t.Fatalf("expected replay, got %s", body)
	}
	if body := callExplicit(map[string]any{"n": 2}); !strings.Contains(body, `"isError":true`) || !strings.Contains(body, `"extension_conflict"`) {
		t.Fatalf("expected extension_conflict, got %s", body)
	}

	// Events appear in ListExtensionEvents and trigger queue, NOT in mcp_audit_log.
	events, err := s.ListExtensionEvents(ctx, p.ID, ext.ID, 20)
	if err != nil || len(events) != 2 {
		t.Fatalf("unexpected extension events: %+v err=%v", events, err)
	}
	pending, err := s.PendingExtensionFires(ctx)
	if err != nil || len(pending) == 0 {
		t.Fatalf("expected queued fire from MCP emit_event, got %v err=%v", pending, err)
	}
	audits, err := s.ListMCPAudit(ctx, p.ID, 0, 50)
	if err != nil || len(audits) != 0 {
		t.Fatalf("ext emit_event must not pollute mcp_audit_log: %+v err=%v", audits, err)
	}

	// Control-plane API tokens and env write token do NOT see or invoke emit_event.
	for _, tok := range []string{mcpToken, envWrite} {
		lw := rpc(tok, map[string]any{"jsonrpc": "2.0", "id": 8, "method": "tools/list"})
		if lw.Code != 200 || strings.Contains(lw.Body.String(), `"emit_event"`) {
			t.Fatalf("control token must not see emit_event: %d %s", lw.Code, lw.Body.String())
		}
		cw := rpc(tok, map[string]any{
			"jsonrpc": "2.0", "id": 9, "method": "tools/call",
			"params": map[string]any{"name": "emit_event", "arguments": map[string]any{"event_id": "x", "payload": map[string]any{}}},
		})
		if cw.Code != 200 || (!strings.Contains(cw.Body.String(), "unknown or unauthorized tool") && !strings.Contains(cw.Body.String(), "project unavailable")) {
			t.Fatalf("control token must not invoke emit_event: %d %s", cw.Code, cw.Body.String())
		}
	}

	// Rotating, revoking, or deleting the extension immediately invalidates old token on MCP.
	ext, newToken, err := s.ChangeExtension(ctx, p.ID, ext.ID, ext.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if w := rpc(extToken, map[string]any{"jsonrpc": "2.0", "id": 10, "method": "ping"}); w.Code != 401 {
		t.Fatalf("expected rotated old token 401 on MCP, got %d %s", w.Code, w.Body.String())
	}
	if w := rpc(newToken, map[string]any{"jsonrpc": "2.0", "id": 11, "method": "ping"}); w.Code != 200 {
		t.Fatalf("expected rotated new token 200 on MCP, got %d %s", w.Code, w.Body.String())
	}
	ext, _, err = s.ChangeExtension(ctx, p.ID, ext.ID, ext.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if w := rpc(newToken, map[string]any{"jsonrpc": "2.0", "id": 12, "method": "ping"}); w.Code != 401 {
		t.Fatalf("expected revoked token 401 on MCP, got %d %s", w.Code, w.Body.String())
	}
	ext, finalToken, err := s.ChangeExtension(ctx, p.ID, ext.ID, ext.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteExtension(ctx, p.ID, ext.ID, ext.Revision); err != nil {
		t.Fatal(err)
	}
	if w := rpc(finalToken, map[string]any{"jsonrpc": "2.0", "id": 13, "method": "ping"}); w.Code != 401 {
		t.Fatalf("expected deleted extension token 401 on MCP, got %d %s", w.Code, w.Body.String())
	}
}
