package runtimeapi

import (
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/resource"
)

func (a *aegissAPI) gitWorkspaces(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	items, err := a.store.ListGitWorkspaces(ctx, project, after, aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, items, func(item db.GitWorkspace) int64 { return item.ID })
}

func (a *aegissAPI) gitWorkspace(w http.ResponseWriter, r *http.Request) (db.GitWorkspace, bool) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return db.GitWorkspace{}, false
	}
	id, ok := aegissID(w, r, "workspace")
	if !ok {
		return db.GitWorkspace{}, false
	}
	workspace, err := a.store.GetGitWorkspace(r.Context(), project, id)
	if err != nil {
		aegissStoreError(w, err)
		return db.GitWorkspace{}, false
	}
	return workspace, true
}

func validDigest(value string) bool {
	if value == "" {
		return true
	}
	if len(value) != 64 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (a *aegissAPI) gitPatch(w http.ResponseWriter, r *http.Request) {
	workspace, ok := a.gitWorkspace(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	edits, err := a.store.ListGitEdits(ctx, workspace)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	patch, err := resource.ArchivedPatch(ctx, a.dataDir, edits)
	if err != nil {
		gitWorkspaceError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"base_revision": workspace.BaseRevision, "patch": string(patch)})
}

func gitWorkspaceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, resource.ErrGitLimit):
		aegissError(w, http.StatusRequestEntityTooLarge, "git_workspace_limit")
	case errors.Is(err, resource.ErrGitFileType):
		aegissError(w, http.StatusUnprocessableEntity, "invalid_git_resource")
	case errors.Is(err, resource.ErrGitUnavailable):
		aegissError(w, http.StatusServiceUnavailable, "git_source_unavailable")
	default:
		aegissStoreError(w, err)
	}
}
