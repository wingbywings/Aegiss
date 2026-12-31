package runtimeapi

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestMeasureWorkspaceUsageCountsRegularFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "readme.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "out", "data.bin"), []byte("1234567890"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("ref"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "alias")
	if err := os.Symlink(filepath.Join(root, "readme.txt"), link); err != nil {
		t.Fatal(err)
	}
	got := measureWorkspaceUsage(context.Background(), root)
	if got != 18 {
		t.Fatalf("measureWorkspaceUsage = %d, want 18", got)
	}
	if measureWorkspaceUsage(context.Background(), filepath.Join(root, "missing")) != 0 {
		t.Fatal("missing workspace should report 0")
	}
}

func TestWorkspaceUsageReusesStoredMeasurementUntilRefresh(t *testing.T) {
	resetWorkspaceUsageCache()
	dataDir := t.TempDir()
	api := &aegissAPI{dataDir: dataDir}
	root := api.explorationWorkspaceRoot(1)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("abcd"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got := api.taskWorkspaceBytes(ctx, 1, false); got != 4 {
		t.Fatalf("first measurement = %d", got)
	}
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("ef"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := api.taskWorkspaceBytes(ctx, 1, false); got != 4 {
		t.Fatalf("stored measurement = %d, want 4", got)
	}
	if got := api.taskWorkspaceBytes(ctx, 1, true); got != 6 {
		t.Fatalf("refreshed measurement = %d, want 6", got)
	}
	api.persistWorkspaceUsage()
	resetWorkspaceUsageCache()
	if got := api.taskWorkspaceBytes(ctx, 1, false); got != 6 {
		t.Fatalf("persisted measurement = %d, want 6", got)
	}
}
