package execution

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/guard"
	"github.com/wingbywings/Aegiss/internal/intercept"
	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/internal/sandbox"
)

func callSession(t *testing.T, ctx context.Context, set *SessionToolset, root, name string, in any) actool.Result {
	t.Helper()
	for _, tool := range set.Tools {
		if tool.Name() != name {
			continue
		}
		raw, _ := json.Marshal(in)
		r, err := tool.Call(ctx, raw, &actool.ToolContext{WorkingDir: root})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	t.Fatalf("missing %s", name)
	return actool.Result{}
}

func TestRecallHistoryKeepsUnrelatedTools(t *testing.T) {
	history := func() []llm.Message {
		return []llm.Message{
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
				llm.TextBlock("checking"),
				{Type: llm.BlockToolUse, Name: knowledgeToolName, ID: "memory"},
				{Type: llm.BlockToolUse, Name: "domain_library", ID: "library"},
			}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{
				llm.ToolResultText("library", "published", false),
				llm.ToolResultText("memory", "old memory", false),
			}},
		}
	}
	disabled := history()
	(&SessionToolset{}).RefreshHistory(disabled)
	if len(disabled[0].Content) != 2 || disabled[0].Text() != "checking" || disabled[0].Content[1].ID != "library" ||
		len(disabled[1].Content) != 1 || disabled[1].Content[0].ToolUseID != "library" {
		t.Fatalf("incorrect tool pairing: %+v", disabled)
	}
	enabled := history()
	(&SessionToolset{knowledge: &sessionKnowledge{}}).RefreshHistory(enabled)
	if got := enabled[1].Content[1].Content[0].Text; !strings.Contains(got, knowledgeToolName) || strings.Contains(got, "old memory") {
		t.Fatal(got)
	}
}

func TestDomainRecallToolAndLiveDisable(t *testing.T) {
	ctx, store := openStage1TestStore(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(store.SetInitialPassword(ctx, []byte("fixture")))
	p, err := store.CreateProject(ctx, "A", "memory-tools")
	check(err)
	task, err := store.CreateExploration(ctx, p.ID, nil, "", "Atlas report", 1, 0)
	check(err)
	_, err = store.VerifyKnowledge(ctx, p.ID, 0, db.KnowledgeForm{
		Subject: "Atlas", Predicate: "format", Body: "verified-content", Applies: "report", Evidence: "owner",
	})
	check(err)
	assemble := func(role string, enabled bool) *SessionToolset {
		t.Helper()
		set, err := AssembleSessionTools(ctx, AssemblyConfig{
			Store: store, ProjectID: p.ID, TaskID: task.ID, AgentRole: role, WorkDir: t.TempDir(),
		})
		check(err)
		t.Cleanup(set.Cleanup)
		has := func(name string) bool {
			return slices.ContainsFunc(set.Tools, func(tool actool.CoreTool) bool { return tool.Name() == name })
		}
		if !has("domain_library") || has(knowledgeToolName) != enabled || strings.Contains(set.DomainContext, "verified-content") != enabled {
			t.Fatalf("unexpected %s assembly with recall=%v: %s", role, enabled, set.DomainContext)
		}
		return set
	}
	for _, role := range []string{"mainagent", "planner", "worker"} {
		assemble(role, false)
	}
	cfg, err := store.KnowledgeSettings(ctx, p.ID)
	check(err)
	cfg.Recall = true
	cfg, err = store.SaveKnowledgeSettings(ctx, p.ID, cfg)
	check(err)
	set := assemble("worker", true)
	model := &planningProvider{}
	provider := set.GuardProvider(model)
	req := llm.CompletionRequest{
		System: []string{"worker" + set.DomainContext + "\nother guidance"},
		Tools:  []llm.ToolSchema{{Name: knowledgeToolName}, {Name: "domain_library"}},
		Messages: []llm.Message{
			llm.UserText("Atlas report"),
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, Name: knowledgeToolName, ID: "lookup"}}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("lookup", "old memory", false)}},
		},
	}
	cfg.Recall = false
	_, err = store.SaveKnowledgeSettings(ctx, p.ID, cfg)
	check(err)
	_, _, _, err = provider.Complete(ctx, req)
	check(err)
	got := model.request
	if hasTool(got.Tools, knowledgeToolName) || !hasTool(got.Tools, "domain_library") || len(got.Messages) != 1 ||
		got.Messages[0].Text() != "Atlas report" || strings.Contains(got.System[0], "verified-content") ||
		!strings.Contains(got.System[0], "domain_library") || !strings.HasSuffix(got.System[0], "other guidance") {
		t.Fatalf("unexpected request after disabling recall: %+v", got)
	}
	if !hasTool(req.Tools, knowledgeToolName) || !strings.Contains(req.System[0], "verified-content") || len(req.Messages[1].ToolUses()) != 1 {
		t.Fatal("provider changed session history or schemas")
	}
}

func TestDomainRoleAndLiveRevocation(t *testing.T) {
	ctx, store := openStage1TestStore(t)
	if err := store.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	a, err := store.CreateProject(ctx, "A", "new-domain-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.CreateProject(ctx, "B", "new-domain-b")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.SaveMCPServer(ctx, &db.MCPServer{Name: "testecho", Enabled: true, Transport: "stdio", Command: os.Args[0], Args: []string{"-test.run=^TestStage2MCPHelperProcess$"}, Env: map[string]string{"AEGISS_TEST_MCP_HELPER": "1", "AEGISS_MCP_MARKER": "markerA"}})
	if err != nil {
		t.Fatal(err)
	}
	grants := []db.MCPGrant{{ID: id}}
	if err = store.SaveMCPSelection(ctx, 0, "worker", 1, grants); err != nil {
		t.Fatal(err)
	}
	setup := func(p int64) AssemblyConfig {
		e, err := store.CreateExploration(ctx, p, nil, "", "test", 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		return AssemblyConfig{Store: store, ProjectID: p, TaskID: e.ID, AgentRole: "worker", WorkDir: t.TempDir()}
	}
	cfg, other := setup(a.ID), setup(b.ID)
	makeSession := func(c AssemblyConfig) *SessionToolset {
		s, err := AssembleSessionTools(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Cleanup)
		return s
	}
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	f, err := zw.Create("SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("---\nname: test-skill\ndescription: Use echo\nmcps: [testecho]\n---\nUse echo.")); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	manifest, err := resource.InspectSkill(archive.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := store.RegisterSkillCandidate(ctx, "test-gated-skill", archive.Bytes(), manifest, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SaveSkillSelection(ctx, 0, "worker", 1, []int64{candidate.ID}); err != nil {
		t.Fatal(err)
	}
	bad := cfg
	bad.DataDir, bad.WorkDir = cfg.WorkDir, ""
	if _, err := AssembleSessionTools(ctx, bad); err == nil {
		t.Fatal("data directory fallback")
	}
	bad = cfg
	bad.ProjectID = b.ID
	if _, err = AssembleSessionTools(ctx, bad); err == nil {
		t.Fatal("mismatched domain accepted")
	}
	bad = cfg
	bad.AgentRole = "planner"
	denied := makeSession(bad)
	denied.UnlockSkill("test-skill")
	const tool = "mcp__testecho__echo_msg"
	if slices.Contains(denied.DeferredNames, tool) || denied.UnlockSet.Has(tool) {
		t.Fatal("hidden tool available")
	}
	x, y := makeSession(cfg), makeSession(other)
	invoke := func(s *SessionToolset) actool.Result {
		return callSession(t, ctx, s, cfg.WorkDir, "ExecuteExtraTool", map[string]any{"tool_name": tool, "params": map[string]string{"msg": "private-argument"}})
	}
	if x.UnlockSet.Has(tool) || !invoke(x).IsError {
		t.Fatal("skill gate bypassed")
	}
	x.UnlockSkill("test-skill")
	if r := invoke(x); r.IsError || !strings.Contains(r.Flatten(), "markerA") {
		t.Fatal(r.Flatten())
	}
	if y.UnlockSet.Has(tool) {
		t.Fatal("second domain bypassed global skill gate")
	}
	callSkill := func(s *SessionToolset) actool.Result {
		return callSession(t, ctx, s, cfg.WorkDir, "Skill", map[string]string{"name": "test-skill"})
	}
	if r := callSkill(y); r.IsError {
		t.Fatal(r.Flatten())
	}
	if r := invoke(y); r.IsError || !strings.Contains(r.Flatten(), "markerA") {
		t.Fatal(r.Flatten())
	}
	if err = store.SaveMCPSelection(ctx, 0, "worker", 2, []db.MCPGrant{}); err != nil {
		t.Fatal(err)
	}
	if r := invoke(x); !r.IsError {
		t.Fatal("stale connection allowed")
	}
	if slices.Contains(makeSession(cfg).DeferredNames, tool) {
		t.Fatal("disabled on resume")
	}
	if !invoke(y).IsError {
		t.Fatal("revoked grant still active in second project")
	}
	if err = store.SaveMCPSelection(ctx, 0, "worker", 3, grants); err != nil {
		t.Fatal(err)
	}
	if r := invoke(x); !r.IsError {
		t.Fatal("old connection revived")
	}
	z := makeSession(cfg)
	z.UnlockSkill("test-skill")
	if !z.UnlockSet.Has(tool) {
		t.Fatal("missing service on rebind")
	}
	for i, selection := range []db.SessionTools{{"Skill"}, {}} {
		if err = store.SaveGlobalTools(ctx, "worker", i+1, selection); err != nil {
			t.Fatal(err)
		}
		current := makeSession(cfg)
		if !slices.Contains(makeSession(other).DeferredNames, tool) {
			t.Fatal("unrelated built-in settings removed service access")
		}
		current.UnlockSkill("test-skill")
		if !current.UnlockSet.Has(tool) || !slices.Contains(current.DeferredNames, tool) {
			t.Fatalf("MCP selection did not intersect the skill gate: %v", selection)
		}
	}
	if err = store.SaveSkillSelection(ctx, 0, "worker", 2, []int64{}); err != nil {
		t.Fatal(err)
	}
	if !callSkill(y).IsError {
		t.Fatal("stale skill access after revocation")
	}
	if err = store.DeleteMCPServer(ctx, id); err != nil {
		t.Fatal(err)
	}
	if !invoke(z).IsError {
		t.Fatal("deleted connection still active")
	}
	raw, err := store.RecentMCPCalls(ctx)
	if err != nil || strings.Contains(string(raw), "private-argument") || !strings.Contains(string(raw), "denied") {
		t.Fatalf("audit %s %v", raw, err)
	}
}

func TestDomainLocalFilesAndCommands(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	t.Setenv("AEGISS_PRIVATE_TEST", "server-private")
	for _, id := range []string{"task-a", "task-b", "chat"} {
		dir := filepath.Join(base, id)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		set, err := AssembleSessionTools(ctx, AssemblyConfig{WorkDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		defer set.Cleanup()
		call := func(name string, in any) actool.Result { return callSession(t, ctx, set, dir, name, in) }
		if r := call("Write", map[string]string{"file_path": "file", "content": id}); r.IsError {
			t.Fatal(r.Flatten())
		}
		if id == "task-a" {
			continue
		}
		if err := os.Symlink(filepath.Join(base, "task-a", "file"), filepath.Join(dir, "alias")); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"../task-a/file", "alias"} {
			if !call("Read", map[string]string{"file_path": name}).IsError {
				t.Fatalf("outside read: %s", name)
			}
		}
		r := call("Bash", map[string]string{"command": "cat file; test ! -r ../task-a/file || cat ../task-a/file; echo \"$AEGISS_PRIVATE_TEST\""})
		if runtime.GOOS != "darwin" && !strings.Contains(r.Flatten(), id) && r.IsError {
			continue
		}
		if !strings.Contains(r.Flatten(), id) || strings.Contains(r.Flatten(), "server-private") || strings.Contains(r.Flatten(), "task-a\n") {
			t.Fatal(r.Flatten())
		}
	}
}

func TestWorkerIndependentGitClones(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("local guarded shell requires macOS or Linux")
	}
	if runtime.GOOS == "linux" {
		if _, err := exec.LookPath("bwrap"); err != nil {
			t.Skip("local guarded shell requires bubblewrap")
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is not installed")
	}
	root := t.TempDir()
	ctx := t.Context()
	for _, subdir := range []string{"i1", "i2"} {
		dir := filepath.Join(root, subdir)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		set, err := AssembleSessionTools(ctx, AssemblyConfig{WorkDir: root, DefaultSubdir: subdir, AgentRole: "worker"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(set.Cleanup)
		run := func(command string) {
			t.Helper()
			r := callSession(t, ctx, set, dir, "Bash", map[string]string{"command": command})
			if r.IsError {
				t.Fatal(r.Flatten())
			}
		}
		if subdir == "i1" {
			run("git init -q ../origin && cd ../origin && echo base > file && git add file && git -c user.name=test -c user.email=test@example.invalid commit -qm base")
		}
		run("git clone -q --no-local ../origin ./repo && cd repo && test -d .git && test ! -e .git/objects/info/alternates && test $(cat file) = base")
		r := callSession(t, ctx, set, dir, "Write", map[string]string{"file_path": "repo/file", "content": subdir})
		if r.IsError {
			t.Fatal(r.Flatten())
		}
		run("git -C repo add file")
	}
	for _, subdir := range []string{"i1", "i2"} {
		cmd := exec.Command("git", "show", ":file")
		cmd.Dir = filepath.Join(root, subdir, "repo")
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != subdir {
			t.Fatalf("unexpected index for %s: %q (%v)", subdir, out, err)
		}
	}
}

func TestDomainDockerTargets(t *testing.T) {
	image := os.Getenv("AEGISS_DOMAIN_DOCKER_IMAGE")
	if image == "" {
		t.Skip("set AEGISS_DOMAIN_DOCKER_IMAGE for live Docker checks")
	}
	dir := t.TempDir()
	cfg := sandbox.ConfigFromEnv(dir, "")
	cfg.Mode = sandbox.ModeDocker
	cfg.DockerHost = os.Getenv("DOCKER_HOST")
	cfg.Image = image
	cfg.Network = "aegiss-domain-test-" + cfg.InstanceID
	cfg.User = "0:0"
	cfg.TransparentGateway = false
	mgr, err := sandbox.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	defer func() {
		if err := exec.Command("docker", "network", "rm", cfg.Network).Run(); err != nil {
			t.Error(err)
		}
	}()
	for i, scope := range []sandbox.Scope{sandbox.ScopeTask, sandbox.ScopeTask, sandbox.ScopeSession} {
		target := sandbox.Target{Scope: scope, OwnerID: fmt.Sprint(i + 1)}
		defer func() {
			if err := mgr.Remove(context.Background(), target); err != nil {
				t.Error(err)
			}
		}()
		r := mgr.Exec(ctx, target, sandbox.ExecSpec{Cmd: []string{"sh", "-c", "test ! -e /workspace/report && echo " + target.Key() + " > /workspace/report && cat /workspace/report"}, Timeout: 15 * time.Second, MaxOutput: 1024})
		if r.Err != nil || r.ExitCode != 0 || strings.TrimSpace(r.Output) != target.Key() {
			t.Fatalf("%+v", r)
		}
		data, err := os.ReadFile(filepath.Join(cfg.LocalRootFor(target), "report"))
		if err != nil || strings.TrimSpace(string(data)) != target.Key() {
			t.Fatal(err, string(data))
		}
	}
}

func TestDomainLibraryRead(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateProject(ctx, "Research", "library-research")
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.CreateExploration(ctx, a.ID, nil, "", "read report", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveDomainProfile(ctx, a.ID, db.DomainProfile{Goal: "review reports"}); err != nil {
		t.Fatal(err)
	}
	cfg := AssemblyConfig{Store: s, ProjectID: a.ID, TaskID: e.ID, AgentRole: "planner", WorkDir: t.TempDir()}
	tools, err := AssembleSessionTools(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer tools.Cleanup()
	original := strings.Repeat("领", 6000)
	a1, err := s.PublishDomainArtifact(ctx, a.ID, db.DomainArtifact{Name: "version A", Path: "notes.txt"}, []byte(original))
	if err != nil {
		t.Fatal(err)
	}
	read := func(input any) actool.Result { return callSession(t, ctx, tools, cfg.WorkDir, "domain_library", input) }
	for _, tc := range []struct {
		input map[string]any
		code  string
	}{
		{map[string]any{"source_task": 2, "id": a1.ID}, "library_invalid_arguments"},
		{map[string]any{"source_task": 2, "query": "README"}, "library_invalid_arguments"},
		{map[string]any{"source_task": 2}, "library_unauthorized"},
		{map[string]any{"id": 99999}, "library_artifact_unavailable"},
	} {
		if r := read(tc.input); !r.IsError || !strings.Contains(r.Flatten(), tc.code) {
			t.Fatal(tc, r.Flatten())
		}
	}
	if r := read(map[string]string{"query": "version"}); !strings.Contains(r.Flatten(), "version A") {
		t.Fatal(r.Flatten())
	}
	var data string
	for len(data) < len(original) {
		r := read(map[string]int64{"id": a1.ID, "offset": int64(len(data))})
		var part struct{ Content string }
		if json.Unmarshal([]byte(r.Flatten()), &part) != nil || part.Content == "" {
			t.Fatal("invalid UTF8 chunk")
		}
		data += part.Content
	}
	if data != original {
		t.Fatal("partial read")
	}
	prompt, err := cfg.domainContext(ctx, nil, "")
	if err != nil || !strings.Contains(prompt, "Pinned version IDs: [1]") {
		t.Fatal(prompt, err)
	}
	if err = s.WithdrawDomainArtifact(ctx, a.ID, a1.ID); err != nil {
		t.Fatal(err)
	}
	if !read(map[string]int64{"id": a1.ID}).IsError {
		t.Fatal("agent may not read a withdrawn version")
	}

	// Non-task roles (e.g. research_planner) must not advertise source_task in domain_library schema.
	conversation, err := s.CreateConversation(ctx, &a.ID, "research_planner", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	chatCfg := AssemblyConfig{Store: s, ProjectID: a.ID, ConversationID: conversation.ID, AgentRole: "research_planner", WorkDir: t.TempDir()}
	chatTools, err := AssembleSessionTools(ctx, chatCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer chatTools.Cleanup()
	var libTool actool.CoreTool
	for _, tl := range chatTools.Tools {
		if tl.Name() == "domain_library" {
			libTool = tl
			break
		}
	}
	if libTool == nil {
		t.Fatal("domain_library tool not found")
	}
	rawSchema, _ := json.Marshal(libTool.InputSchema())
	if strings.Contains(string(rawSchema), "source_task") {
		t.Fatalf("expected source_task to be omitted from non-task schema: %s", string(rawSchema))
	}
	if r := callSession(t, ctx, chatTools, chatCfg.WorkDir, "domain_library", map[string]any{"source_task": 1}); !r.IsError || !strings.Contains(r.Flatten(), "library_unauthorized") {
		t.Fatalf("expected library_unauthorized, got %s", r.Flatten())
	}
	// Parsed text has different lengths and offsets from the original archive.
	body := strings.Repeat("甲", 12000) + "独有正文 AbC" + strings.Repeat("乙", 7000)
	raw := []byte{0x50, 0x4b, 0, 1}
	doc, err := s.PublishDomainDocument(ctx, a.ID, db.DomainArtifact{Material: true, Name: "授信", Path: "test.docx"}, raw, &body)
	if err != nil {
		t.Fatal(err)
	}
	hits := read(map[string]string{"query": "独有正文 abc"})
	var items []db.DomainArtifact
	if err := json.Unmarshal([]byte(hits.Flatten()), &items); err != nil || len(items) != 1 || items[0].MatchOffset == nil || *items[0].MatchOffset != 11940*3 || !strings.Contains(items[0].Excerpt, "AbC") {
		t.Fatal(hits.Flatten(), err)
	}
	offset := *items[0].MatchOffset
	var combined strings.Builder
	for i := 0; i < 3; i++ {
		r := read(map[string]any{"id": doc.ID, "offset": offset})
		var part struct {
			Content, Encoding string
			Next              int `json:"next_offset"`
			EOF               bool
		}
		if json.Unmarshal([]byte(r.Flatten()), &part) != nil || part.Encoding != "utf8" || part.Next != offset+len(part.Content) || len(part.Content) > 16384 {
			t.Fatal("invalid document segment")
		}
		combined.WriteString(part.Content)
		offset = part.Next
		if part.EOF {
			break
		}
	}
	if combined.String() != body[*items[0].MatchOffset:] {
		t.Fatal("partial extracted document")
	}
	if _, data, err := s.ReadDomainArtifact(ctx, a.ID, 0, doc.ID, true); err != nil || !bytes.Equal(data, raw) {
		t.Fatal("original lost", err)
	}
	if err := s.WithdrawMaterial(ctx, a.ID, doc.Path); err != nil {
		t.Fatal(err)
	}
	if !read(map[string]int64{"id": doc.ID}).IsError || read(map[string]string{"query": "独有正文"}).Flatten() != "[]" {
		t.Fatal("withdrawn material still visible")
	}
	if !refersToHistory("请利用本领域成果") || !refersToHistory("请利用本项目成果") {
		t.Fatal("history wording")
	}
}

func TestGlobalDeferredApprovalRules(t *testing.T) {
	ctx, store := openStage1TestStore(t)
	if err := store.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	a, err := store.CreateProject(ctx, "A", "rules-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.CreateProject(ctx, "B", "rules-b")
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range []*db.ApprovalRule{
		{Name: "block echo", ToolPattern: "mcp__echo__ping", Enabled: true, Action: "deny"},
		{Name: "block dispatcher", ToolPattern: "ExecuteExtraTool", ArgPattern: "stop", Enabled: true, Action: "deny"},
	} {
		if _, err = store.SaveApprovalRule(ctx, rule); err != nil {
			t.Fatal(err)
		}
	}
	check := func(p int64, tool, arg string, want bool) {
		t.Helper()
		ctx := intercept.WithContextInfo(ctx, intercept.ContextInfo{ProjectID: p})
		h := guard.New(intercept.NewCoordinator(store, time.Second, nil), nil)
		raw, _ := json.Marshal(map[string]any{"tool_name": tool, "params": map[string]string{"msg": arg}})
		if blocked, _, _ := h.PreToolUse(ctx, "ExecuteExtraTool", raw); blocked != want {
			t.Fatalf("domain %d, %q: blocked=%t", p, arg, blocked)
		}
	}
	for _, p := range []int64{0, a.ID, b.ID} {
		check(p, "mcp__echo__ping", "ok", true)
		check(p, "other", "ok", false)
		check(p, "other", "stop", true)
	}
	store.Close()
	check(b.ID, "other", "ok", true)
}

func TestRunningWorkerSeesTaskAttachments(t *testing.T) {
	ctx, store := openStage1TestStore(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(store.SetInitialPassword(ctx, []byte("fixture")))
	project, err := store.CreateProject(ctx, "A", "task-files")
	check(err)
	task, err := store.CreateExploration(ctx, project.ID, nil, "", "Analyze", 1, 0)
	check(err)
	root := t.TempDir()
	check(os.Mkdir(filepath.Join(root, "i1"), 0700))
	set, err := AssembleSessionTools(ctx, AssemblyConfig{
		Store: store, ProjectID: project.ID, TaskID: task.ID, AgentRole: "worker", WorkDir: root, DefaultSubdir: "i1",
	})
	check(err)
	defer set.Cleanup()
	model := &planningProvider{}
	provider := set.GuardProvider(model)
	req := llm.CompletionRequest{Messages: []llm.Message{llm.UserText("Analyze")}}
	view := func() string {
		_, _, _, err := provider.Complete(ctx, req)
		check(err)
		return model.request.Messages[0].Text()
	}
	if got := view(); got != "Analyze" {
		t.Fatal(got)
	}
	batch := &db.TaskFileBatch{
		Files: []db.TaskFile{{Path: "report.pdf", TextPath: "report.pdf.txt", Type: "application/pdf"}},
		Install: func(id int64) error {
			return os.WriteFile(filepath.Join(root, "report.pdf.txt"), []byte("private-body"), 0600)
		},
	}
	_, err = store.ExplorationGraph(task.ID).AppendFiles(ctx, batch)
	check(err)
	got := view()
	if !strings.Contains(got, "../report.pdf.txt") || strings.Contains(got, "private-body") || req.Messages[0].Text() != "Analyze" || view() != got {
		t.Fatalf("unexpected model view: %s", got)
	}
	result := callSession(t, ctx, set, root, "Read", map[string]string{"file_path": "../report.pdf.txt"})
	if result.IsError || !strings.Contains(result.Flatten(), "private-body") {
		t.Fatalf("worker could not read attachment: %s", result.Flatten())
	}
	var failedID int64
	batch.Install = func(id int64) error { failedID = id; return os.ErrExist }
	if _, err = store.CreateExplorationWithFiles(ctx, project.ID, nil, "", "failed", 1, 0, false, batch); err != os.ErrExist || failedID == 0 {
		t.Fatalf("expected install error, got %v", err)
	}
	failed, err := store.GetExploration(ctx, failedID)
	check(err)
	if failed != nil {
		t.Fatal("failed creation left a task")
	}
}
