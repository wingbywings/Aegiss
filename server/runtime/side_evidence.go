package runtimeapi

import (
	"errors"
	"net/http"
	"strconv"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/sidequestion"
)

func sideError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrSideBusy):
		aegissError(w, 409, "side_busy")
	case errors.Is(err, db.ErrAegissStale):
		aegissError(w, 409, "side_scope_changed")
	case errors.Is(err, db.ErrSideParentGone):
		aegissError(w, 404, "side_scope_not_found")
	case errors.Is(err, db.ErrSideLookup):
		aegissError(w, 400, "invalid_side_lookup")
	default:
		aegissStoreError(w, err)
	}
}

type sideTarget struct {
	Role      string `json:"role"`
	IntentID  int64  `json:"intent_id"`
	Revision  int64  `json:"revision"`
	AttemptID int64  `json:"attempt_id"`
}

func (a *aegissAPI) sideScope(w http.ResponseWriter, r *http.Request, id int64, target sideTarget) (db.SideScope, bool) {
	if r.Method != http.MethodGet && r.URL.Query().Has("archive") {
		aegissError(w, http.StatusBadRequest, "side_archive_read_only")
		return db.SideScope{}, false
	}
	if target.IntentID < 0 || (target.IntentID > 0 && target.Role != "" && target.Role != "worker" && target.Role != strconv.FormatInt(target.IntentID, 10) && target.Role != "planner") {
		aegissError(w, 400, "invalid_side_target")
		return db.SideScope{}, false
	}
	p := a.explorationSideParent(id, target.IntentID, target.Role)
	p.Revision, p.AttemptID = target.Revision, target.AttemptID
	scope, err := a.store.ResolveSideScope(r.Context(), p)
	if err != nil {
		sideError(w, err)
		return scope, false
	}
	return scope, true
}

// Explicit inspection without an LLM or a write to the side thread.
func (a *aegissAPI) previewSideEvidence(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		sideTarget
		Lookups []sidequestion.Source `json:"lookups"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	scope, ok := a.sideScope(w, r, id, req.sideTarget)
	if !ok {
		return
	}
	redact, err := a.store.ProjectTextRedactor(r.Context(), a.store.Vault(), scope.Project)
	if err != nil {
		sideError(w, err)
		return
	}
	for i := range req.Lookups {
		req.Lookups[i].Query = redact(req.Lookups[i].Query)
	}
	report, err := a.store.ReadSideEvidence(r.Context(), scope, req.Lookups, redact)
	if err != nil {
		sideError(w, err)
		return
	}
	aegissJSON(w, 200, report)
}
