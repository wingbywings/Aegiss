package runtimeapi

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/sandbox"
)

const (
	maxWorkspacePreviewBytes  = 1 << 20   // 1 MiB preview cap
	maxWorkspaceSaveBytes     = 2 << 20   // 2 MiB text save cap
	maxWorkspaceDownloadBytes = 32 << 20  // 32 MiB download cap
	maxWorkspaceZipBytes      = 256 << 20 // 256 MiB directory zip cap
	maxWorkspaceZipFiles      = 4000
	maxWorkspaceSearchResults = 500
	maxWorkspaceSearchDepth   = 6
)

type workspaceFileEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
	Ext     string `json:"ext,omitempty"`
}

func (a *aegissAPI) registerWorkspaceFiles(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/explorations/{id}/files", a.auth(a.listWorkspaceFiles))
	mux.HandleFunc("GET /api/v1/explorations/{id}/files/content", a.auth(a.getWorkspaceFileContent))
	mux.HandleFunc("PUT /api/v1/explorations/{id}/files/content", a.auth(a.withWorkspace(a.saveWorkspaceFileContent)))
	mux.HandleFunc("GET /api/v1/explorations/{id}/files/download", a.auth(a.downloadWorkspaceFile))
	mux.HandleFunc("DELETE /api/v1/explorations/{id}/files", a.auth(a.deleteWorkspaceFile))

	mux.HandleFunc("GET /api/v1/projects/{project}/files", a.auth(a.listWorkspaceFiles))
	mux.HandleFunc("GET /api/v1/projects/{project}/files/content", a.auth(a.getWorkspaceFileContent))
	mux.HandleFunc("PUT /api/v1/projects/{project}/files/content", a.auth(a.withWorkspace(a.saveWorkspaceFileContent)))
	mux.HandleFunc("GET /api/v1/projects/{project}/files/download", a.auth(a.downloadWorkspaceFile))
	mux.HandleFunc("DELETE /api/v1/projects/{project}/files", a.auth(a.deleteWorkspaceFile))

	mux.HandleFunc("GET /api/v1/conversations/{id}/files", a.auth(a.listWorkspaceFiles))
	mux.HandleFunc("GET /api/v1/conversations/{id}/files/content", a.auth(a.getWorkspaceFileContent))
	mux.HandleFunc("PUT /api/v1/conversations/{id}/files/content", a.auth(a.withWorkspace(a.saveWorkspaceFileContent)))
	mux.HandleFunc("GET /api/v1/conversations/{id}/files/download", a.auth(a.downloadWorkspaceFile))
	mux.HandleFunc("DELETE /api/v1/conversations/{id}/files", a.auth(a.deleteWorkspaceFile))
}

func (a *aegissAPI) resolveWorkspaceRoot(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r.PathValue("project") != "" {
		projectID, ok := aegissID(w, r, "project")
		if !ok {
			return "", false
		}
		if _, err := a.store.GetProject(r.Context(), projectID); err != nil {
			aegissStoreError(w, err)
			return "", false
		}
		return a.projectWorkspaceRoot(projectID), true
	}
	id, ok := aegissID(w, r, "id")
	if !ok {
		return "", false
	}
	if strings.Contains(r.URL.Path, "/conversations/") {
		item, err := a.store.GetConversation(r.Context(), id)
		if item == nil && err == nil {
			aegissError(w, 404, "not_found")
			return "", false
		} else if err != nil {
			aegissStoreError(w, err)
			return "", false
		}
		return a.conversationWorkspaceRoot(id), true
	}
	if item, err := a.store.GetExploration(r.Context(), id); item == nil && err == nil {
		aegissError(w, 404, "not_found")
		return "", false
	} else if err != nil {
		aegissStoreError(w, err)
		return "", false
	}
	return a.explorationWorkspaceRoot(id), true
}

func (a *aegissAPI) explorationWorkspaceRoot(expID int64) string {
	return taskWorkspaceRoot(a.dataDir, a.activeSandbox(), expID)
}

func taskWorkspaceRoot(dataDir string, sb *sandbox.Manager, expID int64) string {
	if sb != nil && sb.Enabled() {
		return sb.Config().LocalRootFor(sandbox.Target{
			Scope:   sandbox.ScopeTask,
			OwnerID: strconv.FormatInt(expID, 10),
		})
	}
	return filepath.Join(dataDir, "explorations", strconv.FormatInt(expID, 10))
}

func (a *aegissAPI) projectWorkspaceRoot(projectID int64) string {
	return filepath.Join(a.dataDir, "projects", strconv.FormatInt(projectID, 10), "workspace")
}

func conversationWorkspaceOwner(convID int64) string {
	return "conv-" + strconv.FormatInt(convID, 10)
}

func (a *aegissAPI) conversationWorkspaceRoot(convID int64) string {
	owner := conversationWorkspaceOwner(convID)
	if sb := a.activeSandbox(); sb != nil && sb.Enabled() {
		return sb.Config().LocalRootFor(sandbox.Target{
			Scope:   sandbox.ScopeSession,
			OwnerID: owner,
		})
	}
	return filepath.Join(a.dataDir, "sessions", owner)
}

func isSensitiveWorkspaceRel(norm string) bool {
	if norm == "" || norm == "." {
		return false
	}
	parts := strings.Split(norm, "/")
	for i, seg := range parts {
		if seg == ".env" || strings.HasPrefix(seg, ".env.") {
			return true
		}
		if seg == ".git" && i+1 < len(parts) && parts[i+1] == "objects" {
			return true
		}
	}
	return false
}

// resolveSafeWorkspacePath validates rel against path traversal, NUL bytes,
// drive prefixes, sensitive subdirectories, and symlink escapes.
func resolveSafeWorkspacePath(root, rel string) (absPath string, cleanRel string, err error) {
	if root == "" {
		return "", "", errors.New("workspace root unconfigured")
	}
	if strings.ContainsRune(rel, '\x00') {
		return "", "", errors.New("invalid path")
	}
	norm := strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	if strings.HasPrefix(norm, "/") {
		return "", "", errors.New("absolute paths are not allowed")
	}
	if len(norm) >= 2 && ((norm[0] >= 'a' && norm[0] <= 'z') || (norm[0] >= 'A' && norm[0] <= 'Z')) && norm[1] == ':' {
		return "", "", errors.New("drive letters are not allowed")
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", "", errors.New("path traversal is not allowed")
		}
	}
	cleaned := path.Clean("/" + norm)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "." {
		cleaned = ""
	}
	if isSensitiveWorkspaceRel(cleaned) {
		return "", "", errors.New("access to sensitive path denied")
	}
	target := filepath.Clean(root)
	if cleaned != "" {
		target = filepath.Join(target, filepath.FromSlash(cleaned))
	}
	resolved, ok := sandbox.CheckPathWithinRoot(root, target)
	if !ok {
		return "", "", errors.New("path escapes workspace root")
	}
	return resolved, cleaned, nil
}

func (a *aegissAPI) listWorkspaceFiles(w http.ResponseWriter, r *http.Request) {
	root, ok := a.resolveWorkspaceRoot(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	absTarget, cleanRel, err := resolveSafeWorkspacePath(root, rel)
	if err != nil {
		aegissError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	rootInfo, statErr := os.Stat(root)
	if os.IsNotExist(statErr) {
		aegissJSON(w, http.StatusOK, map[string]any{
			"root_exists": false,
			"path":        cleanRel,
			"entries":     []workspaceFileEntry{},
		})
		return
	}
	if statErr != nil || !rootInfo.IsDir() {
		aegissError(w, http.StatusInternalServerError, "workspace_unavailable")
		return
	}

	if q != "" {
		entries := searchWorkspaceEntries(root, cleanRel, absTarget, strings.ToLower(q))
		aegissJSON(w, http.StatusOK, map[string]any{
			"root_exists": true,
			"path":        cleanRel,
			"query":       q,
			"entries":     entries,
		})
		return
	}

	dirEntries, err := os.ReadDir(absTarget)
	if err != nil {
		if os.IsNotExist(err) {
			aegissError(w, http.StatusNotFound, "path_not_found")
			return
		}
		aegissError(w, http.StatusBadRequest, err.Error())
		return
	}

	entries := make([]workspaceFileEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		entryRel := name
		if cleanRel != "" {
			entryRel = cleanRel + "/" + name
		}
		if isSensitiveWorkspaceRel(entryRel) {
			continue
		}
		info, infoErr := de.Info()
		if infoErr != nil {
			continue
		}
		isDir := de.IsDir()
		if de.Type()&os.ModeSymlink != 0 {
			if _, ok := sandbox.CheckPathWithinRoot(root, filepath.Join(absTarget, name)); !ok {
				continue
			}
			if realInfo, sErr := os.Stat(filepath.Join(absTarget, name)); sErr == nil {
				info = realInfo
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
			Size:    info.Size(),
			ModTime: info.ModTime().UTC().Format(time.RFC3339),
			Ext:     ext,
		})
	}
	sortWorkspaceEntries(entries)
	aegissJSON(w, http.StatusOK, map[string]any{
		"root_exists": true,
		"path":        cleanRel,
		"entries":     entries,
	})
}

func searchWorkspaceEntries(root, baseRel, startAbs, needle string) []workspaceFileEntry {
	rootReal, ok := sandbox.CheckPathWithinRoot(root, root)
	if !ok {
		rootReal = filepath.Clean(root)
	}
	results := make([]workspaceFileEntry, 0, 32)
	_ = filepath.WalkDir(startAbs, func(cur string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if cur == startAbs {
			return nil
		}
		name := d.Name()
		if d.IsDir() && (name == ".git" || name == "node_modules") {
			return filepath.SkipDir
		}
		relToStart, err := filepath.Rel(startAbs, cur)
		if err != nil {
			return nil
		}
		slashRel := filepath.ToSlash(relToStart)
		fullRel := slashRel
		if baseRel != "" {
			fullRel = baseRel + "/" + slashRel
		}
		if isSensitiveWorkspaceRel(fullRel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		depth := strings.Count(slashRel, "/") + 1
		if depth > maxWorkspaceSearchDepth {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if _, ok := sandbox.CheckPathWithinRoot(rootReal, cur); !ok {
				return nil
			}
		}
		if strings.Contains(strings.ToLower(name), needle) || strings.Contains(strings.ToLower(fullRel), needle) {
			info, err := d.Info()
			if err == nil {
				ext := ""
				if !d.IsDir() {
					ext = strings.ToLower(filepath.Ext(name))
				}
				results = append(results, workspaceFileEntry{
					Name:    name,
					Path:    fullRel,
					IsDir:   d.IsDir(),
					Size:    info.Size(),
					ModTime: info.ModTime().UTC().Format(time.RFC3339),
					Ext:     ext,
				})
			}
		}
		if len(results) >= maxWorkspaceSearchResults {
			return fs.SkipAll
		}
		return nil
	})
	sortWorkspaceEntries(results)
	return results
}

func sortWorkspaceEntries(entries []workspaceFileEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
}

// Keep a split UTF-8 character at the preview limit from making an otherwise
// valid text file look binary. Leave malformed bytes for the binary check.
func workspacePreviewPrefix(buf []byte, limit int) []byte {
	if len(buf) <= limit {
		return buf
	}
	end := limit
	for end > 0 && limit-end < utf8.UTFMax && !utf8.RuneStart(buf[end]) {
		end--
	}
	if end < limit {
		if _, size := utf8.DecodeRune(buf[end:]); end+size > limit {
			return buf[:end]
		}
	}
	return buf[:limit]
}

func (a *aegissAPI) getWorkspaceFileContent(w http.ResponseWriter, r *http.Request) {
	root, ok := a.resolveWorkspaceRoot(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	absPath, cleanRel, err := resolveSafeWorkspacePath(root, rel)
	if err != nil || cleanRel == "" {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_file_path")
		return
	}
	info, err := os.Stat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			aegissError(w, http.StatusNotFound, "file_not_found")
			return
		}
		aegissError(w, http.StatusBadRequest, err.Error())
		return
	}
	if info.IsDir() {
		aegissError(w, http.StatusBadRequest, "path_is_directory")
		return
	}
	f, err := os.Open(absPath)
	if err != nil {
		aegissError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer f.Close()

	buf, err := io.ReadAll(io.LimitReader(f, maxWorkspacePreviewBytes+utf8.UTFMax))
	if err != nil {
		aegissError(w, http.StatusInternalServerError, err.Error())
		return
	}
	truncated := len(buf) > maxWorkspacePreviewBytes
	buf = workspacePreviewPrefix(buf, maxWorkspacePreviewBytes)
	mimeType := http.DetectContentType(buf)
	isBinary := bytes.IndexByte(buf, 0) >= 0 || !utf8.Valid(buf)
	content := ""
	if !isBinary {
		content = string(buf)
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"path":      cleanRel,
		"size":      info.Size(),
		"mime":      mimeType,
		"is_binary": isBinary,
		"truncated": truncated,
		"content":   content,
	})
}

func (a *aegissAPI) saveWorkspaceFileContent(w http.ResponseWriter, r *http.Request) {
	root, ok := a.resolveWorkspaceRoot(w, r)
	if !ok {
		return
	}
	defer execution.LockWorkspace(root)()
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if !aegissDecodeLimit(w, r, &req, maxWorkspaceSaveBytes+64*1024) {
		return
	}
	if len(req.Content) > maxWorkspaceSaveBytes {
		aegissError(w, http.StatusRequestEntityTooLarge, "content_too_large")
		return
	}
	if !utf8.ValidString(req.Content) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_utf8_content")
		return
	}
	absPath, cleanRel, err := resolveSafeWorkspacePath(root, req.Path)
	if err != nil || cleanRel == "" {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_file_path")
		return
	}
	if info, sErr := os.Lstat(absPath); sErr == nil {
		if info.IsDir() {
			aegissError(w, http.StatusBadRequest, "path_is_directory")
			return
		}
		if info.Mode()&os.ModeSymlink != 0 {
			aegissError(w, http.StatusUnprocessableEntity, "symlink_write_forbidden")
			return
		}
	}
	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		aegissError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, ok := sandbox.CheckPathWithinRoot(root, dir); !ok {
		aegissError(w, http.StatusUnprocessableEntity, "path_escapes_workspace")
		return
	}
	tmp, err := os.CreateTemp(dir, ".aegiss-edit-*")
	if err != nil {
		aegissError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.WriteString(req.Content); err != nil {
		_ = tmp.Close()
		aegissError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		aegissError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := tmp.Close(); err != nil {
		aegissError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.Rename(tmpName, absPath); err != nil {
		aegissError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cleanup = false
	if r.PathValue("project") != "" {
		if projectID, ok := aegissID(w, r, "project"); ok {
			_, code := a.publishDocument(r.Context(), projectID, runstore.DomainArtifact{
				Name:     path.Base(cleanRel),
				Path:     cleanRel,
				Material: true,
			}, []byte(req.Content), false)
			if code == "" {
				a.syncDomainLibrary(r.Context(), projectID)
			}
		}
	}
	info, _ := os.Stat(absPath)
	var size int64 = int64(len(req.Content))
	if info != nil {
		size = info.Size()
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"path":  cleanRel,
		"size":  size,
		"saved": true,
	})
}

func (a *aegissAPI) downloadWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	root, ok := a.resolveWorkspaceRoot(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	absPath, cleanRel, err := resolveSafeWorkspacePath(root, rel)
	if err != nil {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_file_path")
		return
	}
	info, err := os.Stat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			aegissError(w, http.StatusNotFound, "file_not_found")
			return
		}
		aegissError(w, http.StatusBadRequest, err.Error())
		return
	}
	if info.IsDir() {
		a.downloadWorkspaceZip(w, root, absPath, cleanRel)
		return
	}
	if cleanRel == "" {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_file_path")
		return
	}
	if info.Size() > maxWorkspaceDownloadBytes {
		aegissError(w, http.StatusRequestEntityTooLarge, "file_too_large")
		return
	}
	f, err := os.Open(absPath)
	if err != nil {
		aegissError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer f.Close()

	base := strings.ReplaceAll(path.Base(cleanRel), `"`, "_")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+base+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	_, _ = io.CopyN(w, f, info.Size())
}

func (a *aegissAPI) deleteWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	root, ok := a.resolveWorkspaceRoot(w, r)
	if !ok {
		return
	}
	defer execution.LockWorkspace(root)()
	rel := r.URL.Query().Get("path")
	absPath, cleanRel, err := resolveSafeWorkspacePath(root, rel)
	if err != nil || cleanRel == "" {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_file_path")
		return
	}
	info, err := os.Lstat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			aegissError(w, http.StatusNotFound, "path_not_found")
			return
		}
		aegissError(w, http.StatusBadRequest, err.Error())
		return
	}
	if info.IsDir() {
		entries, rErr := os.ReadDir(absPath)
		if rErr != nil {
			aegissError(w, http.StatusInternalServerError, rErr.Error())
			return
		}
		if len(entries) > 0 {
			aegissError(w, http.StatusConflict, "directory_not_empty")
			return
		}
	}
	if err := os.Remove(absPath); err != nil {
		aegissError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if r.PathValue("project") != "" {
		if projectID, ok := aegissID(w, r, "project"); ok {
			_ = a.store.WithdrawMaterial(r.Context(), projectID, cleanRel)
			a.syncDomainLibrary(r.Context(), projectID)
		}
	}
	aegissJSON(w, http.StatusOK, map[string]any{"deleted": true, "path": cleanRel})
}
