package runtimeapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func TestExpertSpawnTaskDependencies(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	otherProj, err := s.CreateProject(ctx, "other-expert-dep", "other")
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	engine := execution.Engine{Store: s, DataDir: dataDir, LLMLimiters: execution.NewLimiterCache()}
	live := NewLiveEngine(s, engine, nil)
	defer live.Shutdown()
	api := &aegissAPI{store: s, engine: engine, live: live, dataDir: dataDir, appCtx: ctx}

	conv, err := s.CreateConversation(ctx, &p.Project, "auto", "Expert dep test", nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. spawn_task schema exposes dependencies.
	var spawnTool actool.CoreTool
	for _, tool := range api.expertTools(p.Project, conv.ID) {
		if tool.Name() == "spawn_task" {
			spawnTool = tool
			break
		}
	}
	if spawnTool == nil {
		t.Fatal("spawn_task tool not found")
	}
	schemaRaw, err := json.Marshal(spawnTool.InputSchema())
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(schemaRaw, &schema); err != nil {
		t.Fatal(err)
	}
	if _, ok := schema.Properties["dependencies"]; !ok {
		t.Fatalf("spawn_task schema missing dependencies: %s", string(schemaRaw))
	}

	// 2. Publish file and non-file artifacts in same domain, and one in another domain.
	zipBytes := bytes.Repeat([]byte{'P', 'K', 0, 0xff}, 1024)
	fileArt, err := s.PublishDomainArtifact(ctx, p.Project, db.DomainArtifact{Name: "bundle", Path: "pkg/data.zip"}, zipBytes)
	if err != nil {
		t.Fatal(err)
	}
	refArt, err := s.PublishDomainArtifact(ctx, p.Project, db.DomainArtifact{Name: "guide", Path: "README.md"}, []byte("guide content"))
	if err != nil {
		t.Fatal(err)
	}
	otherArt, err := s.PublishDomainArtifact(ctx, otherProj.ID, db.DomainArtifact{Name: "secret", Path: "secret.md"}, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}

	// 3. Valid spawn_task with imported file and referenced document.
	autoStart := false
	rawRes, err := api.runExpertTool(ctx, p.Project, conv.ID, "spawn_task", expertArgs{
		Goal:      "reuse library inputs",
		AutoStart: &autoStart,
		Dependencies: []db.DependencyChoice{
			{ArtifactID: fileArt.ID, Import: true},
			{ArtifactID: refArt.ID, Import: false},
		},
	})
	if err != nil {
		t.Fatalf("spawn_task failed: %v", err)
	}
	res, ok := rawRes.(map[string]any)
	if !ok {
		t.Fatalf("unexpected result type: %T", rawRes)
	}
	taskID, ok := res["task_id"].(int64)
	if !ok || taskID <= 0 {
		t.Fatalf("missing task_id in result: %#v", res)
	}
	if res["status"] != "paused" {
		t.Fatalf("expected paused status, got %#v", res["status"])
	}
	deps, ok := res["dependencies"].([]db.TaskDependency)
	if !ok || len(deps) != 2 {
		t.Fatalf("expected 2 dependencies in result, got %#v", res["dependencies"])
	}
	if deps[0].WorkspacePath == "" {
		t.Fatalf("expected imported file workspace_path, got %#v", deps[0])
	}
	if deps[1].WorkspacePath != "" {
		t.Fatalf("expected empty workspace_path for reference artifact, got %#v", deps[1])
	}

	importedPath := filepath.Join(api.explorationWorkspaceRoot(taskID), deps[0].WorkspacePath)
	gotBytes, err := os.ReadFile(importedPath)
	if err != nil {
		t.Fatalf("failed to read imported file %s: %v", importedPath, err)
	}
	if !bytes.Equal(gotBytes, zipBytes) {
		t.Fatal("imported file bytes differ from published artifact")
	}

	// 4. Error cases: artifact kind mismatch.
	if _, err := api.runExpertTool(ctx, p.Project, conv.ID, "spawn_task", expertArgs{
		Goal:         "mismatch file as ref",
		AutoStart:    &autoStart,
		Dependencies: []db.DependencyChoice{{ArtifactID: fileArt.ID, Import: false}},
	}); !errors.Is(err, db.ErrArtifactKind) {
		t.Fatalf("expected ErrArtifactKind for file with import=false, got %v", err)
	}
	if _, err := api.runExpertTool(ctx, p.Project, conv.ID, "spawn_task", expertArgs{
		Goal:         "mismatch ref as import",
		AutoStart:    &autoStart,
		Dependencies: []db.DependencyChoice{{ArtifactID: refArt.ID, Import: true}},
	}); !errors.Is(err, db.ErrArtifactKind) {
		t.Fatalf("expected ErrArtifactKind for non-file with import=true, got %v", err)
	}

	// 5. Error cases: cross-domain and withdrawn artifacts.
	if _, err := api.runExpertTool(ctx, p.Project, conv.ID, "spawn_task", expertArgs{
		Goal:         "cross-domain artifact",
		AutoStart:    &autoStart,
		Dependencies: []db.DependencyChoice{{ArtifactID: otherArt.ID, Import: false}},
	}); !errors.Is(err, db.ErrDependencyUnavailable) {
		t.Fatalf("expected ErrDependencyUnavailable for cross-domain artifact, got %v", err)
	}
	if err := s.WithdrawDomainArtifact(ctx, p.Project, fileArt.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := api.runExpertTool(ctx, p.Project, conv.ID, "spawn_task", expertArgs{
		Goal:         "withdrawn artifact",
		AutoStart:    &autoStart,
		Dependencies: []db.DependencyChoice{{ArtifactID: fileArt.ID, Import: true}},
	}); !errors.Is(err, db.ErrDependencyUnavailable) {
		t.Fatalf("expected ErrDependencyUnavailable for withdrawn artifact, got %v", err)
	}
}
