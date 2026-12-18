package resource

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxGitWorkspaceFiles = 64
const maxGitPatchBytes = 8 << 20

var (
	ErrGitUnavailable = errors.New("archived Git patch could not be generated")
	ErrGitFileType    = errors.New("Git candidate requires a regular UTF-8 file")
	ErrGitLimit       = errors.New("Git workspace exceeded its file or patch limit")
)

type GitFile struct {
	Mode    string
	Content []byte
}

func (f GitFile) Digest() string {
	if f.Mode == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(f.Content))
}

type GitEdit struct {
	Path      string
	Base      GitFile
	Candidate GitFile
}

func ValidRelativeFile(path string) bool {
	if path == "" || path == "." || len(path) > 4096 || !filepath.IsLocal(path) || strings.ContainsAny(path, "\\\x00") {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func GitDirectRestorePoint(path, token string) string {
	return filepath.ToSlash(filepath.Join(filepath.Dir(path), ".aegiss-direct-"+token, "file"))
}

func ValidGitPath(name string) bool {
	if !utf8.ValidString(name) || !ValidRelativeFile(name) || strings.ContainsAny(name, ":\r\n\t") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, ".git") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
	}
	return true
}

// ArchivedPatch reconstructs a historical diff solely from stored file pairs.
func ArchivedPatch(ctx context.Context, scratch string, edits []GitEdit) ([]byte, error) {
	binary, err := exec.LookPath("git")
	if err != nil || !filepath.IsAbs(binary) {
		return nil, ErrGitUnavailable
	}
	if len(edits) == 0 {
		return []byte{}, nil
	}
	if len(edits) > MaxGitWorkspaceFiles {
		return nil, ErrGitLimit
	}
	dir, err := os.MkdirTemp(scratch, "git-patch-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := runGit(ctx, binary, dir, nil, 1024, "init", "--quiet", "--bare", "--template="); err != nil {
		return nil, err
	}
	base, err := writeTree(ctx, binary, dir, edits, false)
	if err != nil {
		return nil, err
	}
	candidate, err := writeTree(ctx, binary, dir, edits, true)
	if err != nil {
		return nil, err
	}
	return runGit(ctx, binary, dir, nil, maxGitPatchBytes, "diff", "--binary", "--no-renames", "--no-ext-diff", "--no-textconv",
		"--src-prefix=a/", "--dst-prefix=b/", base, candidate, "--")
}

func writeTree(ctx context.Context, binary, dir string, edits []GitEdit, candidate bool) (string, error) {
	if _, err := runGit(ctx, binary, dir, nil, 100, "read-tree", "--empty"); err != nil {
		return "", err
	}
	var index bytes.Buffer
	for _, edit := range edits {
		file := edit.Base
		if candidate {
			file = edit.Candidate
		}
		if file.Mode == "" {
			continue
		}
		if !ValidGitPath(edit.Path) || (file.Mode != "100644" && file.Mode != "100755") {
			return "", ErrGitFileType
		}
		oid, err := runGit(ctx, binary, dir, bytes.NewReader(file.Content), 100, "hash-object", "-w", "--no-filters", "--stdin")
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&index, "%s %s\t%s\x00", file.Mode, strings.TrimSpace(string(oid)), edit.Path)
	}
	if _, err := runGit(ctx, binary, dir, &index, 100, "update-index", "-z", "--index-info"); err != nil {
		return "", err
	}
	tree, err := runGit(ctx, binary, dir, nil, 100, "write-tree")
	return strings.TrimSpace(string(tree)), err
}

func runGit(ctx context.Context, binary, dir string, stdin io.Reader, limit int, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := gitCommand(ctx, binary, dir, args...)
	out := gitOutput{limit: limit}
	cmd.Stdin, cmd.Stdout = stdin, &out
	err := cmd.Run()
	if out.exceeded {
		return nil, ErrGitLimit
	}
	if err != nil {
		return nil, ErrGitUnavailable
	}
	return out.buffer.Bytes(), nil
}

func gitCommand(ctx context.Context, binary, dir string, args ...string) *exec.Cmd {
	common := []string{"--no-pager", "--no-replace-objects", "--no-lazy-fetch", "--no-optional-locks", "--literal-pathspecs",
		"-c", "core.hooksPath=" + os.DevNull, "-c", "core.attributesFile=" + os.DevNull, "-c", "core.fsmonitor=false"}
	cmd := exec.CommandContext(ctx, binary, append(common, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ATTR_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=",
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}
	return cmd
}

type gitOutput struct {
	buffer   bytes.Buffer
	limit    int
	exceeded bool
}

func (w *gitOutput) Write(data []byte) (int, error) {
	if len(data) > w.limit-w.buffer.Len() {
		w.exceeded = true
		return 0, ErrGitLimit
	}
	return w.buffer.Write(data)
}
