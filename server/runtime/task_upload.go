package runtimeapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	db "github.com/wingbywings/Aegiss/db/runstore"

	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/material"
)

const (
	maxTaskFiles = 16
	maxTaskBytes = 64 << 20
)

var (
	errTaskPath     = errors.New("invalid_file_path")
	errTaskForm     = errors.New("invalid_attachment_form")
	errTaskLimit    = errors.New("attachment_batch_limit")
	errTaskFileSize = errors.New("upload_too_large")
)

type taskUpload struct {
	db.TaskFileBatch
	contents  map[string]io.Reader
	installed map[string]os.FileInfo
	root      *os.Root
	unlock    func()
}

func taskFileError(w http.ResponseWriter, err error) {
	var large *http.MaxBytesError
	switch {
	case errors.Is(err, db.ErrArtifactKind):
		aegissError(w, 422, db.ErrArtifactKind.Error())
	case errors.Is(err, db.ErrDependencyInvalid):
		aegissError(w, 422, db.ErrDependencyInvalid.Error())
	case errors.Is(err, db.ErrDependencyUnavailable):
		aegissError(w, 409, db.ErrDependencyUnavailable.Error())
	case errors.Is(err, db.ErrDependencyImport):
		aegissError(w, 409, db.ErrDependencyImport.Error())
	case errors.Is(err, os.ErrExist):
		aegissError(w, 409, "file_exists")
	case errors.Is(err, db.ErrTaskClosed):
		aegissError(w, 409, "task_closed")
	case errors.Is(err, errTaskPath):
		aegissError(w, 422, errTaskPath.Error())
	case errors.Is(err, errTaskForm):
		aegissError(w, 400, errTaskForm.Error())
	case errors.Is(err, errTaskLimit), errors.As(err, &large):
		aegissError(w, 413, errTaskLimit.Error())
	case errors.Is(err, errTaskFileSize):
		aegissError(w, 413, errTaskFileSize.Error())
	default:
		aegissStoreError(w, err)
	}
}

func validTaskPath(rel string) bool {
	if len(rel) > 768 || !utf8.ValidString(rel) || strings.ContainsAny(rel, "\\:") || strings.IndexFunc(rel, unicode.IsControl) >= 0 || isSensitiveWorkspaceRel(strings.ToLower(rel)) {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.EqualFold(seg, ".git") || strings.TrimSpace(seg) != seg || len(seg) > 255 {
			return false
		}
	}
	return true
}

// Parse and bound every part before opening a transaction or waking a task.
// Both entry points use the same multipart protocol. Only creation takes a
// JSON task field. The upload destination is never taken from the filename.
func (a *aegissAPI) readTaskUpload(w http.ResponseWriter, r *http.Request, dir string, req *explorationRequest) (*taskUpload, error) {
	if dir != "" && !validTaskPath(dir) {
		return nil, errTaskPath
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTaskBytes+(1<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, errTaskForm
	}
	b := &taskUpload{contents: map[string]io.Reader{}}
	hasTask := false
	remaining := maxTaskBytes
	extracted := 0
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			var large *http.MaxBytesError
			if errors.As(err, &large) {
				return nil, errTaskLimit
			}
			return nil, errTaskForm
		}
		_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if err != nil {
			return nil, errTaskForm
		}
		if part.FormName() == "task" && req != nil && !hasTask && params["filename"] == "" {
			buf, err := io.ReadAll(io.LimitReader(part, (128<<10)+1))
			if err != nil || len(buf) > 128<<10 {
				return nil, errTaskForm
			}
			dec := json.NewDecoder(bytes.NewReader(buf))
			dec.DisallowUnknownFields()
			if dec.Decode(req) != nil || dec.Decode(new(any)) != io.EOF {
				return nil, errTaskForm
			}
			hasTask = true
			continue
		}
		if part.FormName() != "files" {
			return nil, errTaskForm
		}
		if len(b.Files) >= maxTaskFiles {
			return nil, errTaskLimit
		}
		name := params["filename"]
		if strings.Contains(name, "/") || !validTaskPath(name) {
			return nil, errTaskPath
		}
		rel := path.Join(dir, name)
		if !validTaskPath(rel) {
			return nil, errTaskPath
		}
		if b.contents[rel] != nil {
			return nil, os.ErrExist
		}
		data, err := io.ReadAll(io.LimitReader(part, int64(min(remaining, maxWorkspaceDownloadBytes))+1))
		if err != nil {
			return nil, errTaskForm
		}
		if len(data) > maxWorkspaceDownloadBytes {
			return nil, errTaskFileSize
		}
		remaining -= len(data)
		if remaining < 0 {
			return nil, errTaskLimit
		}
		b.contents[rel] = bytes.NewReader(data)
		info := db.TaskFile{Path: rel, Size: len(data), Type: http.DetectContentType(data)}
		ext := strings.ToLower(path.Ext(name))
		if info.Type == "application/zip" && (ext == ".docx" || ext == ".xlsx") {
			if typ := mime.TypeByExtension(ext); typ != "" {
				info.Type = typ
			}
		}
		if ext == ".pdf" || ext == ".docx" || ext == ".xlsx" || info.Type == "application/pdf" {
			text, err := material.Extract(r.Context(), name, data)
			if r.Context().Err() != nil {
				return nil, r.Context().Err()
			}
			switch {
			case errors.Is(err, material.ErrNoText):
				info.Warning = "no_readable_text"
			case errors.Is(err, material.ErrLimit) || len(text) > maxTaskBytes-extracted:
				info.Warning = "material_limit"
			case err != nil:
				info.Warning = "invalid_document"
			default:
				info.TextPath = rel + ".txt"
				if !validTaskPath(info.TextPath) {
					return nil, errTaskPath
				}
				if b.contents[info.TextPath] != nil {
					return nil, os.ErrExist
				}
				extracted += len(text)
				b.contents[info.TextPath] = strings.NewReader(text)
			}
		}
		b.Files = append(b.Files, info)
	}
	if len(b.Files) == 0 || (req != nil && !hasTask) {
		return nil, errTaskForm
	}
	b.Install = func(id int64) error { return b.install(r.Context(), a.explorationWorkspaceRoot(id)) }
	return b, nil
}

// Keep the workspace lock through the activity commit. A pending batch never
// replaces a file, including a symlink or another upload's extracted text.
func (b *taskUpload) install(ctx context.Context, root string) error {
	if b.unlock == nil {
		b.unlock = execution.LockWorkspace(root)
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return err
	}
	if st, err := os.Lstat(root); err != nil || !st.IsDir() {
		return errTaskPath
	}
	var err error
	b.root, err = os.OpenRoot(root)
	if err != nil {
		return err
	}
	b.installed = map[string]os.FileInfo{}
	for rel := range b.contents {
		for sub := path.Dir(rel); sub != "."; sub = path.Dir(sub) {
			st, err := b.root.Lstat(sub)
			if err != nil || !st.IsDir() {
				return errTaskPath
			}
		}
		if _, err := b.root.Lstat(rel); err == nil {
			return os.ErrExist
		} else if !errors.Is(err, os.ErrNotExist) {
			return errTaskPath
		}
	}
	for rel, data := range b.contents {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := b.writeFile(rel, data); err != nil {
			return err
		}
	}
	return nil
}

func (b *taskUpload) writeFile(rel string, data io.Reader) error {
	// Link a completed file without overwriting an existing destination.
	tmp := ".aegiss-upload-" + rand.Text()
	f, err := b.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	defer b.root.Remove(tmp)
	_, err = io.Copy(f, data)
	st, statErr := f.Stat()
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if statErr != nil {
		return statErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := b.root.Link(tmp, rel); err != nil {
		return err
	}
	b.installed[rel] = st
	return nil
}

func (b *taskUpload) finish(success bool) {
	if b.root != nil {
		if !success {
			for rel, st := range b.installed {
				if now, err := b.root.Lstat(rel); err == nil && os.SameFile(now, st) {
					_ = b.root.Remove(rel)
				}
			}
		}
		_ = b.root.Close()
	}
	if b.unlock != nil {
		b.unlock()
	}
}

func (a *aegissAPI) uploadTaskFiles(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	exp, err := a.store.GetExploration(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if exp == nil {
		aegissError(w, 404, "not_found")
		return
	}
	if exp.Status != "open" && exp.Status != "paused" {
		taskFileError(w, db.ErrTaskClosed)
		return
	}
	batch, err := a.readTaskUpload(w, r, r.URL.Query().Get("path"), nil)
	if err != nil {
		taskFileError(w, err)
		return
	}
	// Match publication lock order: workspace before the existing task row.
	batch.unlock = execution.LockWorkspace(a.explorationWorkspaceRoot(id))
	edit, err := a.store.ReviseExploration(r.Context(), id, db.ExplorationEdit{Expected: exp.Revision, Files: &batch.TaskFileBatch})
	batch.finish(err == nil)
	if errors.Is(err, db.ErrAegissStale) {
		aegissError(w, 409, "stale_revision")
		return
	}
	if err != nil {
		taskFileError(w, err)
		return
	}
	a.broadcaster.Publish(expStreamKey(id), batch.Activity)
	a.applyExplorationEdit(edit)
	aegissJSON(w, 201, map[string]any{"files": batch.Files, "status": edit.Task.Status, "revision": edit.Task.Revision})
}

// Imported bytes follow the same exclusive creation, locking and rollback
// path as uploads. Only the server chooses their workspace names.
func (a *aegissAPI) taskInputs(ctx context.Context, b *taskUpload) *taskUpload {
	return prepareTaskInputs(ctx, b, a.explorationWorkspaceRoot)
}

func prepareTaskInputs(ctx context.Context, b *taskUpload, root func(int64) string) *taskUpload {
	if b == nil {
		b = &taskUpload{contents: map[string]io.Reader{}}
	}
	b.Stage = func(name string, data []byte) error {
		if strings.Contains(name, "/") || !validTaskPath(name) {
			return errTaskPath
		}
		if b.contents[name] != nil {
			return os.ErrExist
		}
		b.contents[name] = bytes.NewReader(data)
		return nil
	}
	b.Install = func(id int64) error { return b.install(ctx, root(id)) }
	return b
}

func importedFilePresent(root, name string) bool {
	if name == "" || strings.Contains(name, "/") || !validTaskPath(name) {
		return false
	}
	if st, err := os.Lstat(root); err != nil || !st.IsDir() {
		return false
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer dir.Close()
	st, err := dir.Lstat(name)
	return err == nil && st.Mode().IsRegular()
}

func (a *aegissAPI) importArtifacts(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Revision int64               `json:"revision"`
		Status   string              `json:"status"`
		Items    []db.ArtifactChange `json:"items"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Revision < 1 || len(req.Items) == 0 || len(req.Items) > 16 {
		taskFileError(w, db.ErrDependencyInvalid)
		return
	}
	root := a.explorationWorkspaceRoot(id)
	batch := a.taskInputs(r.Context(), nil)
	batch.Present = func(name string) bool { return importedFilePresent(root, name) }
	// Same lock order and revision boundary as a multipart attachment batch.
	batch.unlock = execution.LockWorkspace(root)
	edit, err := a.store.ReviseExploration(r.Context(), id, db.ExplorationEdit{Expected: req.Revision, ExpectedStatus: req.Status, Files: &batch.TaskFileBatch, Artifacts: req.Items})
	batch.finish(err == nil)
	if errors.Is(err, db.ErrAegissStale) {
		aegissError(w, 409, "stale_revision")
		return
	}
	if errors.Is(err, db.ErrExplorationNotFound) {
		aegissError(w, 404, "not_found")
		return
	}
	if err != nil {
		taskFileError(w, err)
		return
	}
	if batch.Activity.ID != 0 {
		a.broadcaster.Publish(expStreamKey(id), batch.Activity)
	}
	if edit.Replaced {
		a.applyExplorationEdit(edit)
	}
	aegissJSON(w, 200, map[string]any{"revision": edit.Task.Revision, "changed": edit.Replaced || len(batch.Files) > 0, "files": batch.Files, "dependencies": edit.Task.Dependencies, "status": edit.Task.Status})
}
