package execution

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/credential"
)

func TestReActBrowserGrant(t *testing.T) {
	ctx, store := openStage1TestStore(t)
	if err := store.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := store.CreateProject(ctx, "Browser", "browser-test")
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.CreateExploration(ctx, p.ID, nil, "", "Browser", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	engine := &Engine{Store: store, Browser: &BrowserSource{public: true, cli: true}}
	liveURL := os.Getenv("AEGISS_TEST_BROWSER_URL")
	if liveURL != "" {
		engine.Browser = DiscoverBrowser(ctx)
		if engine.Browser == nil {
			t.Fatal("missing local browser image")
		}
	}
	cfg := AssemblyConfig{Store: store, ProjectID: p.ID, TaskID: task.ID, AgentRole: "worker", WorkDir: t.TempDir(), CurrentEngine: func() *Engine { return engine }}
	find := func() actool.CoreTool {
		set, err := AssembleSessionTools(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(set.Cleanup)
		for _, tool := range set.Tools {
			if tool.Name() == "playwright_cli" {
				return tool
			}
		}
		return nil
	}
	if find() == nil {
		t.Fatal("missing default browser grant on fresh installation")
	}
	choices, err := store.SkillSelection(ctx, 0, "worker")
	if err != nil || len(choices.Items) != 1 {
		t.Fatal(choices, err)
	}
	if err = store.SaveSkillSelection(ctx, 0, "worker", choices.Revision, []int64{choices.Items[0].ID}); err != nil {
		t.Fatal(err)
	}
	tool := find()
	if tool == nil {
		t.Fatal("browser absent from authorized Worker")
	}
	call := func(payload string) actool.Result {
		result, err := tool.Call(ctx, json.RawMessage(payload), nil)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if !call(`{"browser":{"command":"snapshot"}}`).IsError || !call(`{"browser":{"command":"open","url":"http://localhost/"}}`).IsError {
		t.Fatal("invalid browser action")
	}
	if liveURL != "" {
		raw, _ := json.Marshal(map[string]any{"browser": browserCommand{Command: "open", URL: liveURL}})
		result := call(string(raw))
		var obs browserObservation
		if result.IsError || json.Unmarshal([]byte(result.Content[0].Text), &obs) != nil || obs.Failed || obs.Snapshot == "" {
			t.Fatalf("browser did not return a page: %v", result)
		}
		if call(`{"browser":{"command":"snapshot"}}`).IsError {
			t.Fatal("lost browser session")
		}
	}
	if err = store.SaveSkillSelection(ctx, 0, "worker", choices.Revision+1, []int64{}); err != nil {
		t.Fatal(err)
	}
	if find() != nil || !call(`{"browser":{"command":"open","url":"https://example.org/"}}`).IsError {
		t.Fatal("revoked browser available")
	}
}

func TestScopedMCPAndSnapshot(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetInitialPassword(ctx, []byte("fixture")))
	a, err := s.CreateProject(ctx, "A", "scope-A")
	must(err)
	b, err := s.CreateProject(ctx, "B", "scope-B")
	must(err)
	conv, err := s.CreateConversation(ctx, &a.ID, "assistant", "test", nil)
	must(err)
	other, err := s.CreateConversation(ctx, &b.ID, "assistant", "other", nil)
	must(err)
	server := &db.MCPServer{Name: "test", Transport: "http", Enabled: true, ProjectIDs: []int64{a.ID}, SaveSnapshots: true}
	id, err := s.SaveMCPServer(ctx, server)
	must(err)
	must(s.SaveMCPSelection(ctx, 0, "assistant", 1, []db.MCPGrant{{ID: id}}))
	for _, p := range []int64{b.ID, 0} {
		items, err := s.AgentMCPServers(ctx, p, "assistant", 0)
		must(err)
		if len(items) != 0 {
			t.Fatal("out of scope credentials")
		}
	}
	items, err := s.AgentMCPServers(ctx, a.ID, "assistant", conv.ID)
	must(err)
	if len(items) != 1 || !items[0].SaveSnapshots {
		t.Fatal("missing scoped service")
	}
	name := "mcp__test__report"
	_, allowed, err := s.BeginMCPCall(ctx, b.ID, 0, other.ID, id, items[0].Stamp, "assistant", name)
	must(err)
	if allowed {
		t.Fatal("out of scope call")
	}
	body := strings.Repeat("test", 10000)
	tool := &boundMCPTool{cfg: AssemblyConfig{Store: s, ProjectID: a.ID, AgentRole: "assistant", ConversationID: conv.ID}, server: id, stamp: items[0].Stamp, saveSnapshots: true,
		CoreTool: actool.Build(actool.Spec{Name: name, Run: func(_ context.Context, _ json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
			return actool.Text(actool.Capture(tc, body)), nil
		}})}
	call := func() actool.Result {
		result, err := tool.Call(ctx, json.RawMessage("{}"), &actool.ToolContext{MaxOutputChars: 1024})
		must(err)
		return result
	}
	for i := 0; i < 2; i++ {
		if result := call(); result.IsError || len(result.Content[0].Text) > 2000 {
			t.Fatal("expected bounded preview")
		}
	}
	versions, err := s.DomainArtifacts(ctx, a.ID, 0, name, true, 0)
	must(err)
	if len(versions) != 2 || versions[0].Version != 2 {
		t.Fatal(versions)
	}
	_, data, err := s.ReadDomainArtifact(ctx, a.ID, 0, versions[0].ID, true)
	must(err)
	if string(data) != body {
		t.Fatal("truncated snapshot")
	}
	m, err := s.GetMCPServer(ctx, id)
	must(err)
	m.ProjectIDs = []int64{b.ID}
	_, err = s.SaveMCPServer(ctx, m)
	must(err)
	if !call().IsError {
		t.Fatal("stale connection after scope edit")
	}
}

func TestMCPDomainCredential(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "A", "pin-A")
	must(err)
	conv, err := s.CreateConversation(ctx, &p.ID, "assistant", "test", nil)
	must(err)
	vault, err := credential.FromKey(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	must(err)
	key, err := s.CreateCredential(ctx, vault, p.ID, "MCP", "http.bearer", []byte("private-pin"), "credential-fixture")
	must(err)
	engine := Engine{Store: s, MCPVault: vault}
	m := &db.MCPServer{Name: "scoped", Transport: "http", URL: "https://example.invalid/mcp", Enabled: true, ProjectIDs: []int64{p.ID}, BearerID: key.ID, BearerVersion: key.Version}
	id, err := s.SaveMCPServer(ctx, m)
	must(err)
	must(s.SaveMCPSelection(ctx, 0, "assistant", 1, []db.MCPGrant{{ID: id}}))
	items, err := s.AgentMCPServers(ctx, p.ID, "assistant", conv.ID)
	must(err)
	if len(items) != 1 {
		t.Fatal("missing pinned service")
	}
	connection, err := engine.MCPConnection(ctx, items[0])
	must(err)
	if connection.Env["Authorization"] != "Bearer private-pin" || items[0].Env["Authorization"] != "" {
		t.Fatal("incorrect credential resolution")
	}
	check := func(want bool) {
		_, allowed, err := s.BeginMCPCall(ctx, p.ID, 0, conv.ID, id, items[0].Stamp, "assistant", "read")
		must(err)
		if allowed != want {
			t.Fatal("stale credential authorization")
		}
	}
	check(true)
	_, err = s.RotateCredential(ctx, vault, p.ID, key.ID, key.Version, []byte("replacement"))
	must(err)
	check(false)
	if _, err = engine.MCPConnection(ctx, items[0]); err == nil {
		t.Fatal("old credential version reused")
	}
}
