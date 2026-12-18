package runtimeapi

import (
	"fmt"
	"mime"
	"net/http"
	"strconv"

	"github.com/wingbywings/Aegiss/internal/execution"
)

func (a *aegissAPI) runPlan(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	steps, err := a.store.ListRunPlan(r.Context(), project, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, steps)
}

func (a *aegissAPI) artifacts(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	items, err := a.store.ListRunArtifacts(r.Context(), project, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, items)
}

func (a *aegissAPI) downloadArtifact(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	item, err := a.store.GetRunArtifact(r.Context(), project, id, r.PathValue("artifact"))
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	data, err := execution.ReadArtifact(a.dataDir, project, id, item)
	if err != nil {
		aegissError(w, http.StatusConflict, "artifact_integrity_error")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": item.Name}))
	w.Header().Set("ETag", fmt.Sprintf("\"%s\"", item.SHA256))
	_, _ = w.Write(data)
}
