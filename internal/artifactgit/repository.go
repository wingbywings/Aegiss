// Package artifactgit mirrors immutable project publication events into a
// private, local-only Git repository. The publication log remains authoritative.
package artifactgit

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const mainRef = "refs/heads/main"
const zeroOID = "0000000000000000000000000000000000000000"

type repository string

// Create only the bare layout we need. Never copy templates, install hooks,
// discover a worktree, or run a command which contacts a remote.
func openRepo(dataDir string, project int64, create bool) (repository, error) {
	if project <= 0 || strings.TrimSpace(dataDir) == "" {
		return "", errors.New("invalid project or data directory")
	}
	base, err := filepath.Abs(dataDir)
	if err != nil {
		return "", err
	}
	root := filepath.Join(base, "domain-git")
	dir := filepath.Join(root, strconv.FormatInt(project, 10)+".git")
	if create {
		if err := os.MkdirAll(base, 0700); err != nil {
			return "", err
		}
	}
	for _, path := range []string{root, dir, filepath.Join(dir, "objects"), filepath.Join(dir, "refs"), filepath.Join(dir, "refs", "heads"), filepath.Join(dir, "refs", "tags")} {
		if create {
			if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
				return "", err
			}
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) && !create {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return "", errors.New("artifact git directory must be private and not a symlink")
		}
	}
	// This store owns its repositories. Refuse local config and alternate
	// object stores, even when inherited user/system Git config is disabled.
	for _, name := range []string{"config", "config.worktree", "objects/info/alternates", "objects/info/http-alternates", "commondir"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			return "", fmt.Errorf("unexpected artifact git file %s", name)
		}
	}
	head := filepath.Join(dir, "HEAD")
	if create {
		if _, err := os.Lstat(head); os.IsNotExist(err) {
			f, err := os.CreateTemp(dir, ".init-*")
			if err != nil {
				return "", err
			}
			defer os.Remove(f.Name())
			_, err = f.WriteString("ref: " + mainRef + "\n")
			closeErr := f.Close()
			if err != nil || closeErr != nil {
				return "", errors.Join(err, closeErr)
			}
			if err := os.Link(f.Name(), head); err != nil && !os.IsExist(err) {
				return "", err
			}
		}
	}
	for _, name := range []string{"HEAD", mainRef, "packed-refs"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if os.IsNotExist(err) && (name != "HEAD" || !create) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", errors.New("unsafe git reference")
		}
		if name == "HEAD" {
			if info.Size() != int64(len("ref: "+mainRef+"\n")) {
				return "", errors.New("unexpected HEAD")
			}
			raw, err := os.ReadFile(head)
			if err != nil || string(raw) != "ref: "+mainRef+"\n" {
				return "", errors.New("unexpected HEAD")
			}
		}
	}
	return repository(dir), nil
}

func (r repository) git(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	binary, err := exec.LookPath("git")
	if err != nil || !filepath.IsAbs(binary) {
		return nil, errors.New("git binary missing or relative")
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = string(r)
	cmd.Env = []string{
		"PATH=/usr/bin:/bin",
		"LC_ALL=C",
		"HOME=/dev/null",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_DIR=" + string(r), "GIT_ALLOW_PROTOCOL=",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=core.hooksPath",
		"GIT_CONFIG_VALUE_0=/dev/null",
		"GIT_CONFIG_KEY_1=core.bare",
		"GIT_CONFIG_VALUE_1=true"}
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return out, nil
}

func validID(id string) bool {
	if len(id) != 40 || id == zeroOID || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (r repository) head(ctx context.Context) (string, error) {
	raw, err := r.git(ctx, nil, "rev-parse", "--verify", "--quiet", mainRef)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	oid := strings.TrimSpace(string(raw))
	if !validID(oid) {
		return "", errors.New("invalid main reference")
	}
	return oid, nil
}

func Head(ctx context.Context, dataDir string, project int64) (string, error) {
	r, err := openRepo(dataDir, project, false)
	if err != nil || r == "" {
		return "", err
	}
	return r.head(ctx)
}

func (r repository) object(ctx context.Context, kind string, data []byte, write bool) (string, error) {
	args := []string{"hash-object", "-t", kind, "--stdin"}
	if write {
		args = append(args, "-w")
	}
	raw, err := r.git(ctx, data, args...)
	if err != nil {
		return "", err
	}
	oid := strings.TrimSpace(string(raw))
	if !validID(oid) {
		return "", errors.New("invalid object ID")
	}
	if !write {
		stored, err := r.git(ctx, nil, "cat-file", kind, oid)
		if err != nil {
			return "", err
		}
		if !bytes.Equal(stored, data) {
			return "", fmt.Errorf("artifact %s object mismatch", kind)
		}
	}
	return oid, nil
}
