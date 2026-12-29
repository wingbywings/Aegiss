package artifactgit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"unicode/utf8"
)

// Write a portable owner backup containing only reviewed history and its tags.
func Bundle(ctx context.Context, root string, project int64, dest string) error {
	r, err := openRepo(root, project, false)
	if err != nil {
		return err
	}
	if r == "" || !filepath.IsAbs(dest) {
		return errors.New("invalid bundle")
	}
	_, err = r.git(ctx, nil, "bundle", "create", dest, mainRef, "--tags", "--")
	return err
}

func Diff(ctx context.Context, old, next []byte) (string, error) {
	if bytes.Equal(old, next) {
		return "", nil
	}
	for _, b := range [][]byte{old, next} {
		if len(b) > 512<<10 || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
			return fmt.Sprintf("Binary or large content (%d → %d bytes)", len(old), len(next)), nil
		}
	}
	dir, err := os.MkdirTemp("", "artifact-diff-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	for name, b := range map[string][]byte{"before": old, "after": next} {
		if err = os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			return "", err
		}
	}
	binary, err := exec.LookPath("git")
	if err != nil || !filepath.IsAbs(binary) {
		return "", errors.New("git binary missing or relative")
	}
	cmd := exec.CommandContext(ctx, binary, "diff", "--no-index", "--no-ext-diff", "--no-textconv", "--no-color", "--", "before", "after")
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=/usr/bin:/bin",
		"LC_ALL=C",
		"HOME=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir),
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=core.hooksPath",
		"GIT_CONFIG_VALUE_0=/dev/null",
	}
	b, err := cmd.Output()
	var ex *exec.ExitError
	if errors.As(err, &ex) && ex.ExitCode() == 1 {
		err = nil
	}
	return string(b), err
}
