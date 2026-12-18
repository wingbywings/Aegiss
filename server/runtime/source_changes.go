package runtimeapi

import (
	"fmt"
	"net/http"
	"strconv"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func (a *aegissAPI) registerSourceChanges(mux *http.ServeMux) {
	const root = "/api/v1/projects/{project}/source-changes"
	mux.HandleFunc("GET "+root, a.auth(a.sourceChanges))
	mux.HandleFunc("GET "+root+"/{change}/patch", a.auth(a.sourceChangePatch))
}

func (a *aegissAPI) sourceChanges(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	changes, err := a.store.SourceChanges(r.Context(), project, after, aegissPageSize+1)
	if err != nil {
		evolutionError(w, err)
		return
	}
	aegissPage(w, changes, func(c db.SourceChange) int64 { return c.ID })
}

func (a *aegissAPI) sourceChangePatch(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	change, ok := aegissID(w, r, "change")
	if !ok {
		return
	}
	release := r.URL.Query().Get("release") == "1"
	patch, digest, err := a.store.SourcePatch(r.Context(), project, change, release)
	if err != nil {
		evolutionError(w, err)
		return
	}
	w.Header().Set("ETag", strconv.Quote(digest))
	if release {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=aegiss-source-%d.patch", change))
		_, _ = w.Write(patch)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]string{"patch": string(patch), "sha256": digest})
}
