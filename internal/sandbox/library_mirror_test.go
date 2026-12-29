package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncDomainLibraryMirror(t *testing.T) {
	dataDir := t.TempDir()
	body := "Extracted PDF text content"

	// Publish v1 of report.md and a binary PDF with extracted text.
	root, err := SyncDomainLibraryMirror(dataDir, 7, []MirrorArtifact{
		{ID: 1, Name: "report.md", Version: 1, Kind: "material", SourcePath: "docs/report.md", Digest: "sha1", Content: []byte("v1")},
		{ID: 2, Name: "spec.pdf", Version: 1, Kind: "material", SourcePath: "spec.pdf", Digest: "sha2", Content: []byte("%PDF-1.4\x00"), Body: &body},
	})
	if err != nil {
		t.Fatalf("SyncDomainLibraryMirror failed: %v", err)
	}
	info1, err := os.Stat(root)
	if err != nil {
		t.Fatalf("stat mirror root failed: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(root, "latest", "report.md"))
	if err != nil || string(got) != "v1" {
		t.Fatalf("expected latest/report.md=v1, got %q err=%v", got, err)
	}
	txtGot, err := os.ReadFile(filepath.Join(root, "latest", ".text", "spec.pdf.txt"))
	if err != nil || string(txtGot) != body {
		t.Fatalf("expected extracted text mirror, got %q err=%v", txtGot, err)
	}

	// Publish v2 of report.md; latest/ should atomically point to v2 while by-id/1 remains immutable.
	if _, err := SyncDomainLibraryMirror(dataDir, 7, []MirrorArtifact{
		{ID: 1, Name: "report.md", Version: 1, Kind: "material", SourcePath: "docs/report.md", Digest: "sha1", Content: []byte("v1")},
		{ID: 2, Name: "spec.pdf", Version: 1, Kind: "material", SourcePath: "spec.pdf", Digest: "sha2", Content: []byte("%PDF-1.4\x00"), Body: &body},
		{ID: 3, Name: "report.md", Version: 2, Kind: "material", SourcePath: "docs/report.md", Digest: "sha3", Content: []byte("v2")},
	}); err != nil {
		t.Fatalf("SyncDomainLibraryMirror v2 failed: %v", err)
	}
	info2, err := os.Stat(root)
	if err != nil || !os.SameFile(info1, info2) {
		t.Fatalf("mirror root inode changed across sync")
	}
	got, err = os.ReadFile(filepath.Join(root, "latest", "report.md"))
	if err != nil || string(got) != "v2" {
		t.Fatalf("expected latest/report.md=v2, got %q err=%v", got, err)
	}
	v1Got, err := os.ReadFile(filepath.Join(root, "by-id", "1", "report.md"))
	if err != nil || string(v1Got) != "v1" {
		t.Fatalf("expected by-id/1/report.md=v1, got %q err=%v", v1Got, err)
	}

	id, digest, ok := LookupLibraryArtifact(root, filepath.Join(root, "latest", "report.md"))
	if !ok || id != 3 || digest != "sha3" {
		t.Fatalf("LookupLibraryArtifact latest mismatch: id=%d digest=%q ok=%v", id, digest, ok)
	}
	id, digest, ok = LookupLibraryArtifact(root, filepath.Join(root, "by-id", "1", "report.md"))
	if !ok || id != 1 || digest != "sha1" {
		t.Fatalf("LookupLibraryArtifact by-id mismatch: id=%d digest=%q ok=%v", id, digest, ok)
	}

	// Withdraw spec.pdf: both latest/spec.pdf, .text/spec.pdf.txt, and by-id/2 must be pruned.
	if _, err := SyncDomainLibraryMirror(dataDir, 7, []MirrorArtifact{
		{ID: 3, Name: "report.md", Version: 2, Kind: "material", SourcePath: "docs/report.md", Digest: "sha3", Content: []byte("v2")},
	}); err != nil {
		t.Fatalf("SyncDomainLibraryMirror prune failed: %v", err)
	}
	for _, removed := range []string{
		filepath.Join(root, "latest", "spec.pdf"),
		filepath.Join(root, "latest", ".text", "spec.pdf.txt"),
		filepath.Join(root, "by-id", "2"),
		filepath.Join(root, "by-id", "1"),
	} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be pruned, err=%v", removed, err)
		}
	}
}

func TestWalletMirrorIsNotMountedWithResearchFiles(t *testing.T) {
	root := t.TempDir()
	public, err := SyncDomainLibraryMirror(root, 17, []MirrorArtifact{
		{ID: 1, Name: "readme.md", Content: []byte("public")},
		{ID: 2, Name: "test.bgwkey", Kind: "wallet", SourcePath: "test.bgwkey", Content: []byte("fixture")},
		{ID: 3, Name: "renamed.txt", Content: []byte("BGWKEY\x00\x01fixture")},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(public, "INDEX.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "bgwkey") || strings.Contains(string(raw), "renamed") {
		t.Fatal("wallet entered shared mirror")
	}
	signer := SignerMirrorRoot(root, 17)
	if _, err := os.Stat(filepath.Join(signer, "latest", "test.bgwkey")); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncDomainLibraryMirror(root, 17, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(signer, "latest", "test.bgwkey")); !os.IsNotExist(err) {
		t.Fatal("withdrawn wallet not pruned")
	}
}
