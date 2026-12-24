package runtimeapi

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/sandbox"
)

const (
	maxTaskCopyBytes = 256 << 20
	maxTaskCopyFiles = 4000
	maxTaskCopyPaths = 50
)

func (a *aegissAPI) listTaskWorkspaceFiles(taskID int64, rel string) (map[string]any, error) {
	root := a.explorationWorkspaceRoot(taskID)
	absTarget, cleanRel, err := resolveSafeWorkspacePath(root, rel)
	if err != nil {
		return nil, err
	}
	rootInfo, statErr := os.Stat(root)
	if os.IsNotExist(statErr) {
		return map[string]any{
			"task_id":     taskID,
			"root_exists": false,
			"path":        cleanRel,
			"entries":     []workspaceFileEntry{},
		}, nil
	}
	if statErr != nil || !rootInfo.IsDir() {
		return nil, fmt.Errorf("workspace_unavailable")
	}
	info, err := os.Stat(absTarget)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("path_not_found")
		}
		return nil, err
	}
	if !info.IsDir() {
		return map[string]any{
			"task_id":     taskID,
			"root_exists": true,
			"path":        cleanRel,
			"entries": []workspaceFileEntry{{
				Name:    path.Base(cleanRel),
				Path:    cleanRel,
				IsDir:   false,
				Size:    info.Size(),
				ModTime: info.ModTime().UTC().Format(time.RFC3339),
				Ext:     strings.ToLower(filepath.Ext(cleanRel)),
			}},
		}, nil
	}
	dirEntries, err := os.ReadDir(absTarget)
	if err != nil {
		return nil, err
	}
	entries := make([]workspaceFileEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if skipWorkspaceInternalName(name) {
			continue
		}
		entryRel := name
		if cleanRel != "" {
			entryRel = cleanRel + "/" + name
		}
		if isSensitiveWorkspaceRel(entryRel) {
			continue
		}
		itemInfo, infoErr := de.Info()
		if infoErr != nil {
			continue
		}
		isDir := de.IsDir()
		if de.Type()&os.ModeSymlink != 0 {
			if _, ok := sandbox.CheckPathWithinRoot(root, filepath.Join(absTarget, name)); !ok {
				continue
			}
			if realInfo, sErr := os.Stat(filepath.Join(absTarget, name)); sErr == nil {
				itemInfo = realInfo
				isDir = realInfo.IsDir()
			}
		}
		ext := ""
		if !isDir {
			ext = strings.ToLower(filepath.Ext(name))
		}
		entries = append(entries, workspaceFileEntry{
			Name:    name,
			Path:    entryRel,
			IsDir:   isDir,
			Size:    itemInfo.Size(),
			ModTime: itemInfo.ModTime().UTC().Format(time.RFC3339),
			Ext:     ext,
		})
	}
	sortWorkspaceEntries(entries)
	return map[string]any{
		"task_id":     taskID,
		"root_exists": true,
		"path":        cleanRel,
		"entries":     entries,
		"download":    "Original task files stay in the task workspace. Copy needed paths into this session with copy_task_files, then tell the user to download them from the conversation Files panel.",
	}, nil
}

func (a *aegissAPI) readTaskWorkspaceFile(ctx context.Context, project, taskID int64, rel string, offset int64, limit int) (map[string]any, error) {
	if offset < 0 {
		return nil, fmt.Errorf("invalid offset")
	}
	if limit <= 0 {
		limit = 16384
	}
	if limit < 4 {
		limit = 4
	}
	if limit > 32768 {
		limit = 32768
	}
	root := a.explorationWorkspaceRoot(taskID)
	absTarget, cleanRel, err := resolveSafeWorkspacePath(root, rel)
	if err != nil || cleanRel == "" {
		return nil, fmt.Errorf("invalid path")
	}
	if isSensitiveWorkspaceRel(cleanRel) {
		return nil, fmt.Errorf("path_forbidden")
	}
	for _, seg := range strings.Split(cleanRel, "/") {
		if skipWorkspaceInternalName(seg) {
			return nil, fmt.Errorf("path_forbidden")
		}
	}
	if _, ok := sandbox.CheckPathWithinRoot(root, absTarget); !ok {
		return nil, fmt.Errorf("path_escapes_workspace")
	}
	info, err := os.Stat(absTarget)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("path_not_found")
		}
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("path_is_directory")
	}
	size := info.Size()
	if offset > size {
		offset = size
	}
	f, err := os.Open(absTarget)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	buf := make([]byte, limit)
	n, readErr := io.ReadFull(f, buf)
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		return nil, readErr
	}
	buf = buf[:n]
	nextOffset := offset + int64(n)
	eof := nextOffset >= size
	hasNul := bytes.IndexByte(buf, 0) >= 0
	if !hasNul {
		// Align chunk boundaries to complete UTF-8 runes so multi-byte text
		// is never misclassified as binary across sequential reads.
		if offset > 0 {
			skip := 0
			for skip < len(buf) && skip < 3 && (buf[skip]&0xC0) == 0x80 {
				skip++
			}
			buf = buf[skip:]
		}
		if !eof && len(buf) > 0 {
			for i := len(buf) - 1; i >= 0 && len(buf)-i <= 3; i-- {
				if (buf[i] & 0xC0) != 0x80 {
					if !utf8.FullRune(buf[i:]) {
						trimmed := len(buf) - i
						buf = buf[:i]
						nextOffset -= int64(trimmed)
					}
					break
				}
			}
		}
	}
	if hasNul || !utf8.Valid(buf) {
		return map[string]any{
			"task_id":     taskID,
			"path":        cleanRel,
			"size":        size,
			"offset":      offset,
			"next_offset": nextOffset,
			"eof":         eof,
			"encoding":    "binary",
			"content":     "",
			"note":        "Binary or non-UTF-8 file content is omitted. Copy the file to this session if the user needs to download it.",
		}, nil
	}
	content := string(buf)
	if a.engine.ProjectRedactor != nil && project > 0 {
		redact, err := a.engine.ProjectRedactor(ctx, project)
		if err != nil {
			return nil, err
		}
		if redact != nil {
			content = redact(content)
		}
	}
	return map[string]any{
		"task_id":     taskID,
		"path":        cleanRel,
		"size":        size,
		"offset":      offset,
		"next_offset": nextOffset,
		"eof":         eof,
		"encoding":    "utf8",
		"content":     content,
	}, nil
}

func (a *aegissAPI) copyTaskFilesToSession(taskID, convID int64, paths []string, dest string) (map[string]any, error) {
	if convID <= 0 {
		return nil, fmt.Errorf("conversation workspace required")
	}
	if len(paths) == 0 || len(paths) > maxTaskCopyPaths {
		return nil, fmt.Errorf("provide 1-%d task-relative paths", maxTaskCopyPaths)
	}
	srcRoot := a.explorationWorkspaceRoot(taskID)
	dstRoot := a.conversationWorkspaceRoot(convID)
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return nil, err
	}
	if resolved, ok := sandbox.CheckPathWithinRoot(srcRoot, srcRoot); ok {
		srcRoot = resolved
	}
	if resolved, ok := sandbox.CheckPathWithinRoot(dstRoot, dstRoot); ok {
		dstRoot = resolved
	}
	defer execution.LockWorkspace(dstRoot)()

	dest = strings.TrimSpace(dest)
	if dest == "" {
		dest = fmt.Sprintf("task-%d-export", taskID)
	}
	_, destRel, err := resolveSafeWorkspacePath(dstRoot, dest)
	if err != nil || destRel == "" {
		return nil, fmt.Errorf("invalid dest")
	}
	destAbs := filepath.Join(dstRoot, filepath.FromSlash(destRel))
	if err := os.MkdirAll(destAbs, 0o755); err != nil {
		return nil, err
	}
	if _, ok := sandbox.CheckPathWithinRoot(dstRoot, destAbs); !ok {
		return nil, fmt.Errorf("dest escapes session workspace")
	}

	copied := make([]string, 0, 16)
	var total int64
	for _, raw := range paths {
		absSrc, cleanRel, err := resolveSafeWorkspacePath(srcRoot, raw)
		if err != nil || cleanRel == "" {
			return nil, fmt.Errorf("invalid task path %q", raw)
		}
		info, err := os.Lstat(absSrc)
		if err != nil {
			return nil, fmt.Errorf("task path %q: %w", cleanRel, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("refusing symlink %q", cleanRel)
		}
		if info.IsDir() {
			err = filepath.WalkDir(absSrc, func(cur string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if d.IsDir() && skipWorkspaceInternalName(d.Name()) {
					return filepath.SkipDir
				}
				inner, err := filepath.Rel(absSrc, cur)
				if err != nil {
					return err
				}
				slashRel := cleanRel
				if inner != "." {
					slashRel = cleanRel + "/" + filepath.ToSlash(inner)
				}
				if isSensitiveWorkspaceRel(slashRel) {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if d.IsDir() {
					return nil
				}
				n, copyErr := copyTaskFileIntoSession(srcRoot, cur, destAbs, slashRel)
				if copyErr != nil {
					return copyErr
				}
				total += n
				if total > maxTaskCopyBytes || len(copied) >= maxTaskCopyFiles {
					return fmt.Errorf("copy_too_large")
				}
				copied = append(copied, destRel+"/"+slashRel)
				return nil
			})
			if err != nil {
				return nil, err
			}
			continue
		}
		n, err := copyTaskFileIntoSession(srcRoot, absSrc, destAbs, cleanRel)
		if err != nil {
			return nil, err
		}
		total += n
		if total > maxTaskCopyBytes || len(copied) >= maxTaskCopyFiles {
			return nil, fmt.Errorf("copy_too_large")
		}
		copied = append(copied, destRel+"/"+cleanRel)
	}
	return map[string]any{
		"task_id":        taskID,
		"dest":           destRel,
		"copied":         copied,
		"files":          len(copied),
		"bytes":          total,
		"session_path":   destRel,
		"user_download":  "Open this conversation's Files panel and download " + destRel + ".",
		"task_originals": "Uncopied originals remain in the task Files tab.",
	}, nil
}

func copyTaskFileIntoSession(srcRoot, srcPath, destAbs, rel string) (int64, error) {
	resolved, ok := sandbox.CheckPathWithinRoot(srcRoot, srcPath)
	if !ok {
		return 0, fmt.Errorf("source path escapes task workspace")
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("refusing non-regular file: %s", filepath.Base(resolved))
	}
	target := filepath.Join(destAbs, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return 0, err
	}
	if _, ok := sandbox.CheckPathWithinRoot(destAbs, filepath.Dir(target)); !ok {
		return 0, fmt.Errorf("destination escapes session workspace")
	}
	in, err := os.Open(resolved)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(target)
		return 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(target)
		return 0, closeErr
	}
	return n, nil
}
