package runtimeapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	db "github.com/wingbywings/Aegiss/db/runstore"

	"github.com/wingbywings/Aegiss/internal/resource"
)

type appSelection struct {
	Revision     string `json:"base_revision"`
	Path         string `json:"path"`
	OriginalSHA  string `json:"base_sha256"`
	CandidateSHA string `json:"candidate_sha256"`
	Hypothesis   string `json:"hypothesis"`
	Check        string `json:"regression_check"`
	Rollback     string `json:"rollback"`
	Verifier     string `json:"verifier"`
}

func (a *aegissAPI) appChanges(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	items, err := a.store.ListAppChanges(ctx, project, after, aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, items, func(item db.AppChange) int64 { return item.ID })
}

func (a *aegissAPI) appChange(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "change")
	if !ok {
		return
	}
	item, err := a.store.GetAppChange(r.Context(), project, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, item)
}

func (a *aegissAPI) appPatch(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	id, ok := aegissID(w, r, "change")
	if !ok {
		return
	}
	item, err := a.store.GetAppChange(r.Context(), project, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	_, edits, err := a.frozenAppEdit(r.Context(), project, item)
	if err != nil {
		gitWorkspaceError(w, err)
		return
	}
	patch, err := resource.ArchivedPatch(r.Context(), a.dataDir, edits)
	if err != nil {
		gitWorkspaceError(w, err)
		return
	}
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=app-change-%d.patch", id))
		w.Header().Set("ETag", strconv.Quote(appDigest(patch)))
		_, _ = w.Write(patch)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]string{"patch": string(patch), "sha256": appDigest(patch)})
}

func (a *aegissAPI) frozenAppEdit(ctx context.Context, project int64, item db.AppChange) (appSelection, []resource.GitEdit, error) {
	var selection appSelection
	if err := json.Unmarshal(item.Selection, &selection); err != nil {
		return selection, nil, err
	}
	workspace, err := a.store.GetGitWorkspace(ctx, project, item.WorkspaceID)
	if err != nil {
		return selection, nil, err
	}
	edits, err := a.store.ListGitEdits(ctx, workspace)
	if err != nil {
		return selection, nil, err
	}
	if workspace.BaseRevision != selection.Revision || len(edits) != 1 || edits[0].Path != selection.Path ||
		edits[0].Base.Digest() != selection.OriginalSHA || edits[0].Candidate.Digest() != selection.CandidateSHA {
		return selection, nil, db.ErrAegissStale
	}
	return selection, edits, nil
}
