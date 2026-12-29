package artifactgit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// pin creates a write-once reference. A caller may retry a completed write,
// but cannot move the reference to a different snapshot.
func (r repository) pin(ctx context.Context, ref, oid string) error {
	path := filepath.Join(string(r), ref)
	if info, err := os.Lstat(filepath.Dir(path)); err == nil && !info.IsDir() {
		return errors.New("unsafe reference directory")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return errors.New("unsafe reference")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	_, err := r.git(ctx, nil, "update-ref", "--no-deref", ref, oid, zeroOID)
	if err == nil {
		return nil
	}
	current, readErr := r.git(ctx, nil, "rev-parse", "--verify", "--quiet", ref)
	if readErr == nil && strings.TrimSpace(string(current)) == oid {
		return nil
	}
	return fmt.Errorf("immutable reference conflict: %w", err)
}

// Propose uses the proposal ID as Seq and the task ID as Artifact. Each
// snapshot is based on the recorded commit, independently of the live main.
func Propose(ctx context.Context, root string, e Entry, base string) (string, error) {
	if e.Operation != "publish" || e.Version != 1 || e.Excluded != "" || (base != "" && !validID(base)) {
		return "", errors.New("invalid proposal")
	}
	manifest, err := e.manifest()
	if err != nil {
		return "", err
	}
	r, err := openRepo(root, e.Project, true)
	if err != nil {
		return "", err
	}
	if base != "" {
		if err := r.requireCommit(ctx, base); err != nil {
			return "", err
		}
	}
	oid, err := r.snapshot(ctx, e, base, manifest, true)
	if err != nil {
		return "", err
	}
	ref := fmt.Sprintf("refs/heads/task-%d-%d", e.Artifact, e.Seq)
	if err := r.pin(ctx, ref, oid); err != nil {
		return "", err
	}
	return oid, nil
}

func (r repository) requireCommit(ctx context.Context, oid string) error {
	typ, err := r.git(ctx, nil, "cat-file", "-t", oid)
	if err != nil {
		return err
	}
	if string(typ) != "commit\n" {
		return errors.New("expected commit")
	}
	return nil
}

// Tag anchors a published event using a lightweight, immutable version tag.
func Tag(ctx context.Context, root string, project, seq int64, oid string) error {
	if seq <= 0 || !validID(oid) {
		return errors.New("invalid version tag")
	}
	r, err := openRepo(root, project, false)
	if err != nil {
		return err
	}
	if r == "" {
		return errors.New("missing project repository")
	}
	if err := r.requireCommit(ctx, oid); err != nil {
		return err
	}
	return r.pin(ctx, fmt.Sprintf("refs/tags/version-%d", seq), oid)
}
