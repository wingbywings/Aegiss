package runtimeapi

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/material"
)

func (a *aegissAPI) materialFile(w http.ResponseWriter, r *http.Request) {
	root, ok := a.resolveWorkspaceRoot(w, r)
	if !ok {
		return
	}
	project, _ := aegissID(w, r, "project")
	raw := r.URL.Query().Get("path")
	_, rel, err := resolveSafeWorkspacePath(root, raw)
	if err != nil || rel == "" || raw != rel || !utf8.ValidString(rel) || strings.ContainsAny(rel, "\r\n\t") || len(path.Base(rel)) > 255 {
		aegissError(w, 422, "invalid_file_path")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		item, err := a.store.ActiveMaterial(r.Context(), project, rel)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, 200, map[string]any{"version": item})
	case http.MethodDelete:
		defer execution.LockWorkspace(root)()
		if err := a.store.WithdrawMaterial(r.Context(), project, rel); err != nil {
			aegissStoreError(w, err)
			return
		}
		a.syncDomainLibrary(r.Context(), project)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPost:
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/octet-stream" {
			aegissError(w, 415, "octet_stream_required")
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWorkspaceDownloadBytes))
		if err != nil {
			uploadError(w, err)
			return
		}
		defer execution.LockWorkspace(root)()
		if err = createMaterial(root, rel, data); err != nil {
			if errors.Is(err, os.ErrExist) {
				aegissError(w, 409, "file_exists")
			} else {
				aegissError(w, 422, "cannot_create_file")
			}
			return
		}
		result := map[string]any{"path": rel, "size": len(data)}
		// Unified domain library: manual uploads are published by default so all
		// tasks in the domain can read them immediately. Callers can explicitly pass
		// reference=false to keep a draft, or require_text=true to reject binaries.
		if r.URL.Query().Get("reference") != "false" {
			requireText := r.URL.Query().Get("require_text") == "true"
			item, code := a.publishDocument(r.Context(), project, db.DomainArtifact{Name: path.Base(rel), Path: rel, Material: true}, data, requireText)
			if code != "" {
				result["reference_error"] = code
			} else {
				result["version"] = item
				a.syncDomainLibrary(r.Context(), project)
			}
		}
		aegissJSON(w, 201, result)
	}
}

func createMaterial(root, rel string, data []byte) error {
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	// Only target an existing folder in this workspace. Reject aliases, including
	// links within the root, so a reference always maps to a unique source path.
	for sub := path.Dir(rel); sub != "."; sub = path.Dir(sub) {
		st, err := dir.Lstat(sub)
		if err != nil || !st.IsDir() {
			return os.ErrInvalid
		}
	}
	f, err := dir.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = dir.Remove(rel)
	}
	return err
}

func (a *aegissAPI) publishDocument(ctx context.Context, project int64, item db.DomainArtifact, raw []byte, requireText bool) (db.DomainArtifact, string) {
	text, err := material.Extract(ctx, item.Path, raw)
	var body *string
	switch {
	case err == nil && strings.TrimSpace(text) != "":
		body = &text
	case errors.Is(err, material.ErrLimit):
		return item, "material_limit"
	case err != nil && !errors.Is(err, material.ErrNoText):
		return item, "invalid_document"
	case requireText:
		return item, "no_readable_text"
	}
	saved, err := a.store.PublishDomainDocument(ctx, project, item, raw, body)
	if err != nil {
		return item, "storage_error"
	}
	return saved, ""
}
