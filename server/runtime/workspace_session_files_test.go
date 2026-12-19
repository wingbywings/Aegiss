package runtimeapi

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/wingbywings/Aegiss/internal/execution"
)

func TestConversationAndTaskWorkspaceRoots(t *testing.T) {
	tmp := t.TempDir()
	api := &aegissAPI{dataDir: tmp, engine: execution.Engine{DataDir: tmp}}
	if got := api.conversationWorkspaceRoot(3); got != filepath.Join(tmp, "sessions", "conv-3") {
		t.Fatalf("conversationWorkspaceRoot = %q", got)
	}
	if got := api.explorationWorkspaceRoot(1); got != filepath.Join(tmp, "explorations", "1") {
		t.Fatalf("explorationWorkspaceRoot = %q", got)
	}
}

func TestBuildWorkspaceZipIncludesFolder(t *testing.T) {
	root := t.TempDir()
	bundle := filepath.Join(root, "task1_bundle")
	if err := os.MkdirAll(bundle, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "README.md"), []byte("bundle"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".tmp", "scratch"), []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}

	payload, name, err := buildWorkspaceZip(root, bundle, "task1_bundle")
	if err != nil {
		t.Fatal(err)
	}
	if name != "task1_bundle.zip" {
		t.Fatalf("filename = %q", name)
	}
	zr, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != 1 || zr.File[0].Name != "task1_bundle/README.md" {
		t.Fatalf("zip entries = %#v", zr.File)
	}
}

func TestCopyTaskFilesToSession(t *testing.T) {
	tmp := t.TempDir()
	api := &aegissAPI{dataDir: tmp, engine: execution.Engine{DataDir: tmp}}
	taskRoot := api.explorationWorkspaceRoot(1)
	if err := os.MkdirAll(filepath.Join(taskRoot, "i20", "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskRoot, "i20", "out", "signals.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskRoot, "i74_RUN_REPORT.md"), []byte("report"), 0o644); err != nil {
		t.Fatal(err)
	}

	listed, err := api.listTaskWorkspaceFiles(1, "i20")
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := listed["entries"].([]workspaceFileEntry)
	if len(entries) != 1 || entries[0].Path != "i20/out" || !entries[0].IsDir {
		t.Fatalf("listTaskWorkspaceFiles = %#v", listed)
	}

	result, err := api.copyTaskFilesToSession(1, 3, []string{"i20/out", "i74_RUN_REPORT.md"}, "task1_bundle")
	if err != nil {
		t.Fatal(err)
	}
	if result["files"] != 2 {
		t.Fatalf("copy result = %#v", result)
	}
	sessionRoot := api.conversationWorkspaceRoot(3)
	got, err := os.ReadFile(filepath.Join(sessionRoot, "task1_bundle", "i20", "out", "signals.json"))
	if err != nil || string(got) != `{"ok":true}` {
		t.Fatalf("copied signals = %q err=%v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(sessionRoot, "task1_bundle", "i74_RUN_REPORT.md"))
	if err != nil || string(got) != "report" {
		t.Fatalf("copied report = %q err=%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(taskRoot, "i74_RUN_REPORT.md")); err != nil {
		t.Fatal("task original should remain")
	}

	if _, err := api.copyTaskFilesToSession(1, 3, []string{"../sessions/conv-3"}, "task1_bundle"); err == nil {
		t.Fatal("expected traversal to be rejected")
	}
}
