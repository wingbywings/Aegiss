package execution

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBindWorkspaceRejectsAnotherInstance(t *testing.T) {
	root := t.TempDir()
	if err := BindWorkspace(root, "first"); err != nil {
		t.Fatal(err)
	}
	if err := BindWorkspace(root, "second"); err == nil {
		t.Fatal("workspace accepted an unrelated database")
	}
	if err := BindWorkspace(root, "first"); err != nil {
		t.Fatalf("workspace marker changed after rejected bind: %v", err)
	}
}

func TestBindWorkspaceRejectsUnmarkedData(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "previous-data"), []byte("archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := BindWorkspace(root, "new"); err == nil {
		t.Fatal("workspace accepted an existing unmarked directory")
	}
}
