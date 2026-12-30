package runtimeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/objective"
)

func itoa(v int64) string {
	return strconv.FormatInt(v, 10)
}

type testRuntimePlan struct {
	Project int64
	Config  db.ResearchPlanConfig
}

func m3RuntimeFixture(t *testing.T) (context.Context, *db.AegissStore, testRuntimePlan) {
	t.Helper()
	ctx, s := openRuntimeTestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("test")); err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, "plans", "plans")
	if err != nil {
		t.Fatal(err)
	}
	draft := testRuntimePlan{
		Project: project.ID,
		Config: db.ResearchPlanConfig{
			Template: db.ResearchTemplateGeneral,
			Schedule: objective.Schedule{Timezone: "Asia/Shanghai", At: "09:00", Weekdays: []int{1}, WindowMinutes: 30, Misfire: "latest"},
			Limits:   db.ResearchLimits{Calls: 20, Tokens: 200000, Concurrent: 2, Workers: 1, Minutes: 60},
		},
	}
	return ctx, s, draft
}

func TestWorkbenchHTTPCompatibility(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "tasks", "tasks")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateProject(ctx, "other", "other")
	if err != nil {
		t.Fatal(err)
	}
	api := &aegissAPI{store: s, dataDir: t.TempDir(), broadcaster: NewBroadcaster()}
	create := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/", bytes.NewBufferString(body))
		req.SetPathValue("project", itoa(p.ID))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.createExploration(w, req)
		return w
	}
	if w := create(`{"project_id":` + itoa(other.ID) + `,"goal":"foreign","auto_start":false}`); w.Code != 400 {
		t.Fatal(w.Code)
	}
	w := create(`{"goal":"one run","restricted_writes":true,"auto_start":false,"triggers":[{"kind":"continuous","cooldown_seconds":30,"max_runs":5,"workspace_mode":"inherit","carryover":true,"limits":{"calls":20,"tokens":200000,"workers":1,"concurrent":2,"minutes":60}}],"enable_triggers":true}`)
	if w.Code != 201 {
		t.Fatal(w.Body.String())
	}
	var e db.Exploration
	if err = json.Unmarshal(w.Body.Bytes(), &e); err != nil || !e.RestrictedWrites || e.Status != "paused" {
		t.Fatal(e, err)
	}
	key := "react:" + itoa(e.ID)
	item, err := s.WorkbenchTask(ctx, p.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	foundContinuous := false
	for _, tr := range item.Triggers {
		if tr.Type == "continuous" && tr.Enabled {
			foundContinuous = true
		}
	}
	if !foundContinuous {
		t.Fatalf("expected enabled inline continuous trigger, got %+v", item.Triggers)
	}
	read := func(project int64, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.SetPathValue("project", itoa(project))
		req.SetPathValue("key", key)
		out := httptest.NewRecorder()
		api.workbenchRead(out, req, path)
		return out
	}
	var list struct {
		Tasks []db.WorkbenchTask `json:"tasks"`
	}
	w = read(p.ID, "")
	if err = json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Tasks) != 1 {
		t.Fatal(w.Body.String(), err)
	}
	for _, path := range []string{"/{key}", "/{key}/executions", "/{key}/triggers"} {
		if w = read(p.ID, path); w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		if w = read(other.ID, path); w.Code != 404 {
			t.Fatal(w.Body.String())
		}
	}
	old, err := s.ListExplorations(ctx, p.ID)
	if err != nil || len(old) != 1 {
		t.Fatal(err, old)
	}
}

func TestCopyWorkspaceSnapshotFiltersEntries(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "1")
	dst := filepath.Join(root, "2")
	for _, dir := range []string{
		src,
		filepath.Join(src, "notes"),
		filepath.Join(src, ".tool-out"),
		filepath.Join(src, ".git"),
		filepath.Join(src, "__pycache__"),
		filepath.Join(src, ".venv", "bin"),
		filepath.Join(src, "node_modules", "pkg"),
		filepath.Join(src, "sub"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		filepath.Join(src, "state.json"):                      `{"step":2}`,
		filepath.Join(src, "collector.py"):                    "print('ok')\n",
		filepath.Join(src, "notes", "summary.md"):             "hello",
		filepath.Join(src, ".tool-out", "cache.txt"):          "skip me",
		filepath.Join(src, ".git", "HEAD"):                    "ref: refs/heads/main",
		filepath.Join(src, ".env"):                            "SECRET=1",
		filepath.Join(src, "__pycache__", "evil.pyc"):         "pyc",
		filepath.Join(src, "sub", "mod.pyc"):                  "pyc",
		filepath.Join(src, "helper.so"):                       "elf",
		filepath.Join(src, "libx.so.1"):                       "elf",
		filepath.Join(src, "sitecustomize.py"):                "hook",
		filepath.Join(src, "usercustomize.py"):                "hook",
		filepath.Join(src, "hook.pth"):                        "import os",
		filepath.Join(src, ".venv", "bin", "python"):          "bin",
		filepath.Join(src, "node_modules", "pkg", "index.js"): "js",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(src, "state.json"), filepath.Join(src, "link.json")); err != nil {
		t.Fatal(err)
	}
	copied, err := copyWorkspaceSnapshot(src, dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(copied) != 3 {
		t.Fatalf("expected 3 copied files, got %v", copied)
	}
	for _, skip := range []string{
		".tool-out/cache.txt",
		".git/HEAD",
		".env",
		"link.json",
		"__pycache__/evil.pyc",
		"sub/mod.pyc",
		"helper.so",
		"libx.so.1",
		"sitecustomize.py",
		"usercustomize.py",
		"hook.pth",
		".venv/bin/python",
		"node_modules/pkg/index.js",
	} {
		if _, err := os.Stat(filepath.Join(dst, skip)); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be skipped, err=%v", skip, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dst, "notes", "summary.md"))
	if err != nil || string(data) != "hello" {
		t.Fatalf("expected copied note, got %q err=%v", string(data), err)
	}
}

func TestContinuousInheritWithImportedDependency(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "dep-inherit", "dep-inherit")
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	api := &aegissAPI{store: s, dataDir: dataDir, broadcaster: NewBroadcaster()}

	depBytes := []byte("artifact-payload-v1")
	art, err := s.PublishDomainArtifact(ctx, p.ID, db.DomainArtifact{Name: "config", Path: "config.json", Kind: db.ArtifactFile}, depBytes)
	if err != nil {
		t.Fatal(err)
	}
	b1 := api.taskInputs(ctx, nil)
	b1.Dependencies = []db.DependencyChoice{{ArtifactID: art.ID, Import: true, Inherit: true}}
	root, err := s.CreateExplorationWithFiles(ctx, p.ID, nil, "run 1", "keep running", 1, 0, false, &b1.TaskFileBatch)
	b1.finish(err == nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(root.Dependencies) != 1 || root.Dependencies[0].WorkspacePath == "" {
		t.Fatalf("expected imported dependency workspace path, got %+v", root.Dependencies)
	}
	depFile := root.Dependencies[0].WorkspacePath
	rootWS := api.explorationWorkspaceRoot(root.ID)
	if err := os.WriteFile(filepath.Join(rootWS, "ledger.json"), []byte(`{"round":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.SetExplorationStatus(ctx, root.ID, "achieved", "done"); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	tr, err := s.SaveTaskTrigger(ctx, p.ID, root.ID, db.TriggerConfig{
		Kind:          "manual",
		WorkspaceMode: db.WorkspaceModeInherit,
		Carryover:     true,
		Limits:        db.ResearchLimits{Calls: 20, Tokens: 200000, Concurrent: 1, Workers: 1, Minutes: 60},
	}, now)
	if err != nil {
		t.Fatal(err)
	}

	b2 := api.taskInputs(ctx, nil)
	fire, err := s.DispatchTaskTrigger(ctx, p.ID, tr.ID, tr.Revision, "next-run", now, &b2.TaskFileBatch)
	b2.finish(err == nil && !fire.Replay && fire.Task > 0)
	if err != nil {
		t.Fatal(err)
	}
	if fire.State != "started" || fire.Task == 0 {
		t.Fatalf("expected next run to start cleanly, got state=%q reason=%q task=%d", fire.State, fire.Reason, fire.Task)
	}
	nextWS := api.explorationWorkspaceRoot(fire.Task)
	gotDep, err := os.ReadFile(filepath.Join(nextWS, depFile))
	if err != nil || string(gotDep) != string(depBytes) {
		t.Fatalf("expected reimported dependency %s, got %q err=%v", depFile, string(gotDep), err)
	}
	gotLedger, err := os.ReadFile(filepath.Join(nextWS, "ledger.json"))
	if err != nil || string(gotLedger) != `{"round":1}` {
		t.Fatalf("expected inherited ledger.json, got %q err=%v", string(gotLedger), err)
	}
	// Verify the reimported dependency was skipped from inherited_files accounting.
	nextExp, err := s.GetExploration(ctx, fire.Task)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(nextExp.Description, "Inherited workspace files: 1") || !strings.Contains(nextExp.Description, "ledger.json") || strings.Contains(nextExp.Description, depFile) {
		t.Fatalf("expected only ledger.json in inherited workspace files context, got description:\n%s", nextExp.Description)
	}
}
