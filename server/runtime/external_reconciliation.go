package runtimeapi

import (
	"net/http"
	"strconv"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func (a *aegissAPI) externalReconciliation(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	if r.Method == http.MethodGet {
		after, ok := aegissCursor(w, r)
		if !ok {
			return
		}
		items, err := a.store.ListExternalReconciliation(ctx, project, run, after, aegissPageSize+1)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissPage(w, items, func(item db.ExternalReconciliation) int64 { return item.AttemptID })
		return
	}
	attempt, ok := aegissID(w, r, "attempt")
	if !ok {
		return
	}
	revision, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	var input struct {
		Disposition string `json:"disposition"`
		Evidence    string `json:"input_version"`
	}
	if !aegissDecode(w, r, &input) {
		return
	}
	evidence, err := strconv.ParseInt(input.Evidence, 10, 64)
	if err != nil || evidence <= 0 || strconv.FormatInt(evidence, 10) != input.Evidence || !db.ValidExternalDisposition(input.Disposition) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_external_reconciliation")
		return
	}
	upload, path, err := a.store.GetProjectUpload(ctx, project, evidence)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if _, err := execution.ReadProjectUpload(a.dataDir, project, path, upload, taskplan.MaxBytes); err != nil {
		aegissError(w, http.StatusConflict, "invalid_reconciliation_evidence")
		return
	}
	decision, err := a.store.ReconcileExternalAttempt(ctx, project, run, attempt, int64(revision), input.Disposition, evidence)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, decision)
}
