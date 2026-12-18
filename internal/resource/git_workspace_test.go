package resource

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchivedPatchUsesStoredBlobs(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is unavailable")
	}
	source := t.TempDir()
	gitRun := func(dir string, args ...string) string {
		t.Helper()
		raw, err := runGit(t.Context(), git, dir, nil, 4096, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(raw))
	}
	write := func(dir, path, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(source, "init", "--quiet", "--template=")
	write(source, "app.txt", "base\n")
	gitRun(source, "add", "app.txt")
	gitRun(source, "-c", "user.name=Aegiss fixture", "-c", "user.email=fixture@example.org", "commit", "--quiet", "-m", "base")
	base := gitRun(source, "rev-parse", "HEAD")
	write(source, "app.txt", "staged\n")
	gitRun(source, "add", "app.txt")
	write(source, "app.txt", "unstaged\n")
	originalIndex := gitRun(source, "diff", "--cached", "--no-ext-diff")
	file := GitFile{Mode: "100644", Content: []byte("base\n")}
	patch, err := ArchivedPatch(t.Context(), t.TempDir(), []GitEdit{
		{Path: "app.txt", Base: file, Candidate: GitFile{Mode: file.Mode, Content: []byte("candidate\n")}},
		{Path: "new.txt", Candidate: GitFile{Mode: "100644", Content: []byte("new\n")}},
	})
	if err != nil || !bytes.Contains(patch, []byte("-base\n+candidate\n")) || !bytes.Contains(patch, []byte("+++ b/new.txt")) {
		t.Fatalf("unexpected patch: %s %v", patch, err)
	}
	if gitRun(source, "rev-parse", "HEAD") != base || gitRun(source, "diff", "--cached", "--no-ext-diff") != originalIndex {
		t.Fatal("candidate changed the original repository or index")
	}
	actual, err := os.ReadFile(filepath.Join(source, "app.txt"))
	if err != nil || string(actual) != "unstaged\n" {
		t.Fatal("candidate changed the original working file")
	}
	clean := t.TempDir()
	gitRun(clean, "init", "--quiet", "--template=")
	write(clean, "app.txt", "base\n")
	if _, err := runGit(t.Context(), git, clean, bytes.NewReader(patch), 1024, "apply", "--check"); err != nil {
		t.Fatalf("patch failed verification against the original base: %v", err)
	}
}
