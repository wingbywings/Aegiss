package runstore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/wingbywings/Aegiss/internal/artifactgit"
	"os"
	"path/filepath"
	"testing"
)

func gitFixture(t *testing.T) (context.Context, *AegissStore, string, int64) {
	t.Helper()
	ctx, dsn, _ := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	t.Cleanup(func() { s.Close() })
	requireP0(t, s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "Library", "lib")
	requireP0(t, err)
	return ctx, s, dsn, p.ID
}

func TestArtifactGitRoundTrip(t *testing.T) {
	ctx, s, dsn, p := gitFixture(t)
	root := t.TempDir()
	a := DomainArtifact{Name: "alpha", Path: "note.md", Kind: ArtifactMaterial}
	old, err := s.PublishDomainArtifact(ctx, p, a, []byte("one"))
	requireP0(t, err)
	requireP0(t, s.WithdrawDomainArtifact(ctx, p, old.ID))
	a, err = s.PublishDomainArtifact(ctx, p, a, []byte("two"))
	requireP0(t, err)
	// Simulate a database from before the history migration.
	_, err = s.pool.ExecContext(ctx, "DELETE FROM domain_artifact_history")
	requireP0(t, err)
	dry, err := s.ArtifactGit(ctx, root, p, "dry-run")
	requireP0(t, err)
	ids, err := s.PendingGitProjects(ctx)
	requireP0(t, err)
	if dry.Events != 3 || len(ids) != 0 {
		t.Fatal(dry, ids)
	}
	if _, err = os.Stat(filepath.Join(root, "domain-git")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	run := func(store *AegissStore, dir, action string) GitReport {
		r, e := store.ArtifactGit(ctx, dir, p, action)
		requireP0(t, e)
		return r
	}
	first := run(s, root, "apply")
	if first.Head == "" || run(s, root, "verify") != first {
		t.Fatal(first)
	}
	_, err = s.UpdateDomainArtifactMeta(ctx, p, a.ID, "renamed", "summary", "")
	requireP0(t, err)
	_, err = s.PublishDomainArtifact(ctx, p, DomainArtifact{Name: "private", Path: "private.bgwkey", Kind: ArtifactWallet}, []byte("BGWKEYfixture"))
	requireP0(t, err)
	requireP0(t, s.WithdrawMaterial(ctx, p, "note.md"))
	requireP0(t, s.WithdrawDomainArtifact(ctx, p, a.ID))
	second := run(s, root, "sync")
	if second.Events != 6 || second.Head == first.Head || second.Excluded != 1 || run(s, root, "verify") != second {
		t.Fatal(second)
	}
	original, data, err := s.ReadDomainArtifact(ctx, p, 0, old.ID, true)
	requireP0(t, err)
	if original.Withdrawn == nil || string(data) != "one" || !original.Created.Equal(old.Created) || original.Version != 1 {
		t.Fatal(original)
	}
	// Crash between update-ref and SQL acknowledgement.
	_, err = s.pool.ExecContext(ctx, "UPDATE domain_artifact_history SET commit_oid=NULL WHERE seq=6")
	requireP0(t, err)
	if run(s, root, "sync") != second {
		t.Fatal("replay changed head")
	}
	for _, scope := range []int64{p, 0} {
		restored := restoreGitFixture(t, ctx, dsn, scope)
		directory := t.TempDir()
		if run(restored, directory, "apply") != second || run(restored, directory, "verify") != second {
			t.Fatal("restore changed history")
		}
	}
	_, err = s.pool.ExecContext(ctx, "UPDATE domain_artifact_history SET digest=repeat('a',64) WHERE seq=2")
	requireP0(t, err)
	if _, err = s.ArtifactGit(ctx, root, p, "verify"); !errors.Is(err, ErrArtifactProjection) {
		t.Fatal(err)
	}
}

func restoreGitFixture(t *testing.T, ctx context.Context, dsn string, scope int64) *AegissStore {
	t.Helper()
	_, target, _ := newAegissTestDatabase(t)
	err := ReadRecovery(ctx, dsn, scope, func(c RecoveryCatalog, read func(string, func([]byte) error) error) error {
		return RestoreRecovery(ctx, target, c, "fixture", func(load func(string, []json.RawMessage) error) error {
			for _, table := range c.Tables {
				if err := read(table, func(row []byte) error { return load(table, []json.RawMessage{row}) }); err != nil {
					return err
				}
			}
			return nil
		}, func(BackupInventory) error { return nil })
	})
	requireP0(t, err)
	pool, err := aegissPool(target)
	requireP0(t, err)
	t.Cleanup(func() { pool.Close() })
	return &AegissStore{pool: pool}
}

func TestGitRestoreRejectsOIDBeforeRefUpdate(t *testing.T) {
	ctx, s, _, p := gitFixture(t)
	_, err := s.PublishDomainArtifact(ctx, p, DomainArtifact{Name: "test", Path: "a.txt"}, []byte("a"))
	requireP0(t, err)
	_, err = s.ArtifactGit(ctx, t.TempDir(), p, "apply")
	requireP0(t, err)
	_, err = s.pool.ExecContext(ctx, "UPDATE domain_artifact_history SET commit_oid=repeat('f',40)")
	requireP0(t, err)
	root := t.TempDir()
	if _, err = s.ArtifactGit(ctx, root, p, "apply"); err == nil {
		t.Fatal("accepted corrupt commit id")
	}
	head, err := artifactgit.Head(ctx, root, p)
	requireP0(t, err)
	if head != "" {
		t.Fatal(head)
	}
}
