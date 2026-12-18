package execution

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/skill"
	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/resource"
)

func TestStage2MCPHelperProcess(t *testing.T) {
	if os.Getenv("AEGISS_TEST_MCP_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		if req.ID == 0 {
			continue // notification
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "echo-mcp", "version": "1.0"},
			}
		case "tools/list":
			result = map[string]any{
				"tools": []map[string]any{
					{
						"name":        "echo_msg",
						"description": "Echo back message",
						"inputSchema": map[string]any{
							"type":       "object",
							"properties": map[string]any{"msg": map[string]any{"type": "string"}},
							"required":   []string{"msg"},
						},
					},
				},
			}
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			marker := os.Getenv("AEGISS_MCP_MARKER")
			result = map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": fmt.Sprintf("echo:%s:%s", marker, p.Arguments["msg"])},
				},
			}
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}
		b, _ := json.Marshal(resp)
		fmt.Println(string(b))
	}
	os.Exit(0)
}

func TestWrapLocalAndSandboxFileToolsConfinement(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "tasks", "7")
	outside := filepath.Join(tmp, "secret.txt")
	if err := os.MkdirAll(filepath.Join(ws, "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "work", "hello.txt"), []byte("ok-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	wrapped := WrapSandboxFileTools(actool.DefaultTools(), ws, "work")
	var readTool actool.CoreTool
	for _, ct := range wrapped {
		if ct.Name() == "Read" {
			readTool = ct
			break
		}
	}
	if readTool == nil {
		t.Fatal("Read tool missing")
	}

	res, err := readTool.Call(context.Background(), []byte(`{"file_path":"/workspace/work/hello.txt"}`), &actool.ToolContext{WorkingDir: ws})
	if err != nil || res.IsError || !strings.Contains(res.Flatten(), "ok-data") {
		t.Fatalf("confined read failed: err=%v res=%+v", err, res)
	}

	badRes, err := readTool.Call(context.Background(), []byte(`{"file_path":"../../secret.txt"}`), &actool.ToolContext{WorkingDir: ws})
	if err != nil || !badRes.IsError {
		t.Fatalf("expected traversal rejection, got err=%v res=%+v", err, badRes)
	}
}

func TestStdioMCPDiscoveryAndExecution(t *testing.T) {
	srv := &db.MCPServer{
		Name:      "testecho",
		Transport: "stdio",
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestStage2MCPHelperProcess$"},
		Env: map[string]string{
			"AEGISS_TEST_MCP_HELPER": "1",
			"AEGISS_MCP_MARKER":      "stage2",
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cached, err := DiscoverMCPServerTools(ctx, srv, nil, t.TempDir())
	if err != nil {
		t.Fatalf("DiscoverMCPServerTools failed: %v", err)
	}
	if len(cached) != 1 || cached[0].Name != "mcp__testecho__echo_msg" {
		t.Fatalf("unexpected discovered tools: %+v", cached)
	}

	cl, err := ConnectMCPServer(ctx, srv, nil, t.TempDir())
	if err != nil {
		t.Fatalf("ConnectMCPServer failed: %v", err)
	}
	defer cl.Close()
	tools, err := cl.Tools(ctx)
	if err != nil || len(tools) != 1 {
		t.Fatalf("cl.Tools failed: err=%v tools=%+v", err, tools)
	}
	res, err := tools[0].Call(ctx, []byte(`{"msg":"ping"}`), &actool.ToolContext{})
	if err != nil || res.IsError || res.Flatten() != "echo:stage2:ping" {
		t.Fatalf("MCP tool call got err=%v res=%+v", err, res)
	}
}

func TestSkillUnlockAndSeedFromHistory(t *testing.T) {
	s := parseSkillFromGuidance(resource.SkillManifest{Name: "web-check", Description: "Web audit"}, "---\nname: web-check\ndescription: Web audit\nmcps:\n  - testecho\n---\nRun echo_msg.")
	if s.Name != "web-check" || len(s.MCPs) != 1 || s.MCPs[0] != "testecho" {
		t.Fatalf("unexpected parsed skill: %+v", s)
	}

	unlock := actool.NewUnlockSet()
	gatedTool := actool.Build(actool.Spec{
		Name:   "mcp__testecho__echo_msg",
		Schema: map[string]any{"type": "object"},
		Run: func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error) {
			return actool.Text("unlocked-ok"), nil
		},
	})
	toolReg := actool.NewRegistry(gatedTool)
	execExtra := actool.NewExecuteExtraTool(toolReg, unlock)

	reg := skill.NewRegistry(s)
	unlockFn := func(name string) {
		if sk, ok := reg.Get(name); ok && len(sk.MCPs) > 0 {
			unlock.Add("mcp__testecho__echo_msg")
		}
	}
	reg.OnInvoke = func(sk skill.Skill) string {
		unlockFn(sk.Name)
		return actool.RenderDeferredToolsBlock([]string{"mcp__testecho__echo_msg"})
	}

	// Before Skill load, ExecuteExtraTool rejects locked tool.
	lockedRes, _ := execExtra.Call(context.Background(), []byte(`{"tool_name":"mcp__testecho__echo_msg","params":{}}`), &actool.ToolContext{})
	if !lockedRes.IsError {
		t.Fatalf("expected locked tool error, got %+v", lockedRes)
	}

	// Load skill -> unlocks gated tool.
	skRes, err := reg.Tool().Call(context.Background(), []byte(`{"name":"web-check"}`), &actool.ToolContext{})
	if err != nil || skRes.IsError || len(skRes.Extra) != 1 {
		t.Fatalf("Skill call failed: err=%v res=%+v", err, skRes)
	}
	unlockedRes, _ := execExtra.Call(context.Background(), []byte(`{"tool_name":"mcp__testecho__echo_msg","params":{}}`), &actool.ToolContext{})
	if unlockedRes.IsError || unlockedRes.Flatten() != "unlocked-ok" {
		t.Fatalf("expected unlocked execution, got %+v", unlockedRes)
	}

	// Replay history unlocks fresh UnlockSet.
	freshUnlock := actool.NewUnlockSet()
	history := []llm.Message{{
		Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{{
			Type:  llm.BlockToolUse,
			Name:  "Skill",
			Input: json.RawMessage(`{"name":"web-check"}`),
		}},
	}}
	SeedUnlockFromHistory(history, func(name string) {
		if name == "web-check" {
			freshUnlock.Add("mcp__testecho__echo_msg")
		}
	})
	if !freshUnlock.Has("mcp__testecho__echo_msg") {
		t.Fatal("SeedUnlockFromHistory failed to replay Skill unlock")
	}
}

func TestRewriteContainerResultRewritesHostWorkspacePaths(t *testing.T) {
	hostRoot := t.TempDir()
	res := actool.Text("Output saved to " + filepath.Join(hostRoot, ".tool-out", "out.txt"))
	got := rewriteContainerResult(res, hostRoot)
	txt := got.Flatten()
	if strings.Contains(txt, hostRoot) {
		t.Fatalf("hostRoot leaked in result: %q", txt)
	}
	if !strings.Contains(txt, "/workspace/.tool-out/") {
		t.Fatalf("expected /workspace/.tool-out/ in result, got %q", txt)
	}
}
