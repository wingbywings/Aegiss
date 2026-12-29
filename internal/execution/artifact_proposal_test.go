package execution

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestProposalFile(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"file.txt", ".env", "leak.txt"} {
		data := "hello"
		if name == "leak.txt" {
			data = "BGWKEYfixture"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("file.txt", filepath.Join(dir, "alias.txt")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".", "", "alias.txt", "../other", ".env", "leak.txt", "missing.txt"} {
		if _, err := ProposalFile(dir, name); !errors.Is(err, db.ErrArtifactKind) {
			t.Fatalf("%q: got err=%v, want ErrArtifactKind", name, err)
		}
	}
	if _, err := ProposalFile(filepath.Join(dir, "nonexistent"), "file.txt"); !errors.Is(err, db.ErrArtifactKind) {
		t.Fatalf("missing root: got err=%v, want ErrArtifactKind", err)
	}
	if data, err := ProposalFile(dir, "file.txt"); err != nil || string(data) != "hello" {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "i42")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "report.md"), []byte("worker output"), 0600); err != nil {
		t.Fatal(err)
	}
	rel, data, err := resolveProposalFile(dir, "i42", "report.md")
	if err != nil || rel != "i42/report.md" || string(data) != "worker output" {
		t.Fatalf("resolveProposalFile: rel=%q data=%q err=%v", rel, string(data), err)
	}
}
