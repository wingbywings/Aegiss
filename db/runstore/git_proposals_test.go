package runstore

import (
	"errors"
	"github.com/wingbywings/Aegiss/internal/artifactgit"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitProposalsReviewAndRecovery(t *testing.T) {
	ctx, s, dsn, p := gitFixture(t)
	root := t.TempDir()
	task, err := s.CreateExploration(ctx, p, nil, "", "proposal", 1, 0)
	requireP0(t, err)
	other, err := s.CreateProject(ctx, "Other", "other")
	requireP0(t, err)
	if _, err = s.ProposeArtifact(ctx, root, other.ID, task.ID, "note", "note.md", []byte("foreign")); !errors.Is(err, ErrArtifactKind) {
		t.Fatal(err)
	}
	for _, v := range []struct{ path, data string }{{"private.bgwkey", "mock"}, {"note.md", "password=example"}, {"../note.md", "unsafe"}} {
		if _, err = s.ProposeArtifact(ctx, root, p, task.ID, "note", v.path, []byte(v.data)); !errors.Is(err, ErrArtifactKind) {
			t.Fatal(v.path, err)
		}
	}
	propose := func(data string) GitProposal {
		v, err := s.ProposeArtifact(ctx, root, p, task.ID, "note", "note.md", []byte(data))
		requireP0(t, err)
		return v
	}
	syncHead := func() string {
		r, err := s.ArtifactGit(ctx, root, p, "sync")
		requireP0(t, err)
		return r.Head
	}
	first := propose("v1")
	stale := propose("v2")
	if first.Base != "" || first.Branch == "" || first.State != "pending" || syncHead() != "" {
		t.Fatal(first)
	}
	if _, _, err = s.GitProposalData(ctx, other.ID, first.ID); !errors.Is(err, ErrArtifactKind) {
		t.Fatal(err)
	}
	if err = s.ReviewArtifact(ctx, root, p, first.ID, "", stale.Branch, true); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	requireP0(t, s.ReviewArtifact(ctx, root, p, first.ID, "", first.Branch, true))
	if err = s.ReviewArtifact(ctx, root, p, stale.ID, "", stale.Branch, true); !errors.Is(err, ErrAegissStale) {
		t.Fatal("unprojected write", err)
	}
	head := syncHead()
	if head == "" || head == first.Branch {
		t.Fatal("missing independent publication")
	}
	if err = s.ReviewArtifact(ctx, root, p, stale.ID, head, stale.Branch, true); !errors.Is(err, ErrAegissStale) {
		t.Fatal("stale base", err)
	}
	if err = s.ReviewArtifact(ctx, root, p, first.ID, head, first.Branch, false); !errors.Is(err, ErrAegissStale) {
		t.Fatal("review replay", err)
	}
	requireP0(t, s.ReviewArtifact(ctx, root, p, stale.ID, head, stale.Branch, false))
	second := propose("v2")
	if second.Base != head || second.ID == stale.ID {
		t.Fatal(second)
	}
	requireP0(t, s.ReviewArtifact(ctx, root, p, second.ID, head, second.Branch, true))
	head = syncHead()
	rows, err := s.DomainArtifacts(ctx, p, 0, "", true, 0)
	requireP0(t, err)
	if len(rows) != 2 || rows[0].Version != 2 || rows[1].Version != 1 {
		t.Fatal(rows)
	}
	old := rows[1]
	if err = s.RestoreArtifact(ctx, p, old.ID, ""); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	if err = s.RestoreArtifact(ctx, other.ID, old.ID, ""); !errors.Is(err, ErrArtifactKind) {
		t.Fatal(err)
	}
	requireP0(t, s.RestoreArtifact(ctx, p, old.ID, head))
	head = syncHead()
	rows, err = s.DomainArtifacts(ctx, p, 0, "", true, 0)
	requireP0(t, err)
	if len(rows) != 3 || rows[0].Version != 3 || rows[0].Digest != old.Digest || rows[0].ID == old.ID {
		t.Fatal(rows)
	}
	list, err := s.GitProposals(ctx, p)
	requireP0(t, err)
	if len(list) != 3 || list[0].State != "merged" || list[1].State != "rejected" || list[2].State != "merged" {
		t.Fatal(list)
	}
	restored := restoreGitFixture(t, ctx, dsn, p)
	dir := t.TempDir()
	r, err := restored.ArtifactGit(ctx, dir, p, "apply")
	requireP0(t, err)
	if r.Head != head {
		t.Fatal(r)
	}
	requireP0(t, restored.RebuildProposals(ctx, dir, p))
	requireP0(t, restored.RebuildProposals(ctx, dir, p))
	snapshot, content, err := restored.GitProposalData(ctx, p, second.ID)
	requireP0(t, err)
	if snapshot.Branch != second.Branch || string(content) != "v2" {
		t.Fatal(snapshot)
	}
}

func TestGitRestoreExclusions(t *testing.T) {
	ctx, s, _, p := gitFixture(t)
	root := t.TempDir()
	for _, a := range []DomainArtifact{
		{Name: "private", Path: "key.bgwkey", Kind: ArtifactWallet},
		{Name: "secret", Path: "memo.txt", Kind: ArtifactMaterial},
		{Name: "removed", Path: "public.txt", Kind: ArtifactMaterial},
	} {
		v, err := s.PublishDomainArtifact(ctx, p, a, []byte("example"))
		requireP0(t, err)
		if v.Name == "removed" {
			requireP0(t, s.WithdrawDomainArtifact(ctx, p, v.ID))
		}
		r, err := s.ArtifactGit(ctx, root, p, "sync")
		requireP0(t, err)
		if err = s.RestoreArtifact(ctx, p, v.ID, r.Head); !errors.Is(err, ErrArtifactKind) {
			t.Fatal(v.Name, err)
		}
	}
}

func TestGitViewsAndBundle(t *testing.T) {
	ctx, s, _, p := gitFixture(t)
	root := t.TempDir()
	a := DomainArtifact{Name: "program", Path: "script.py", Kind: ArtifactFile}
	first, err := s.PublishDomainArtifact(ctx, p, a, []byte("print(1)\n"))
	requireP0(t, err)
	second, err := s.PublishDomainArtifact(ctx, p, a, []byte("print(2)\n"))
	requireP0(t, err)
	r, err := s.ArtifactGit(ctx, root, p, "apply")
	requireP0(t, err)
	head, tree, err := s.GitHistory(ctx, p, 0, true)
	requireP0(t, err)
	if head != r.Head || len(tree) != 1 || tree[0].Artifact != second.ID {
		t.Fatal(tree)
	}
	diff, err := s.GitDiff(ctx, p, first.ID, second.ID, 0)
	requireP0(t, err)
	if !strings.Contains(diff, "+print(2)") {
		t.Fatal(diff)
	}
	requireP0(t, s.TagArtifact(ctx, root, p, 1))
	file := filepath.Join(root, "test.bundle")
	requireP0(t, artifactgit.Bundle(ctx, root, p, file))
	heads, err := exec.Command("git", "bundle", "list-heads", file).Output()
	requireP0(t, err)
	if !strings.Contains(string(heads), "refs/tags/version-1") || !strings.Contains(string(heads), head) {
		t.Fatal(string(heads))
	}
	requireP0(t, s.WithdrawDomainArtifact(ctx, p, first.ID))
	if _, err = s.GitDiff(ctx, p, first.ID, second.ID, 0); err == nil {
		t.Fatal("withdrawn diff")
	}
}
