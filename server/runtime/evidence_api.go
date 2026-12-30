package runtimeapi

import (
	"mime"
	"net/http"
	"path"
	"strconv"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func validateAcceptance(a db.Acceptance) error {
	if a.File != "" && !validTaskPath(a.File) {
		return errTaskPath
	}
	return a.Validate()
}
func (a *aegissAPI) listReceipts(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	graph := a.store.ExplorationGraph(id)
	list := graph.Receipts
	if r.URL.Query().Get("interrupt") == "pause" {
		list = graph.PauseReceipts
	}
	items, err := list(r.Context(), before)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]any{"items": items})
}
func (a *aegissAPI) listAttempts(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	items, err := a.store.ExplorationGraph(id).Attempts(r.Context(), before)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]any{"items": items})
}
func (a *aegissAPI) listRevisions(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	items, err := a.store.ExplorationGraph(id).RevisionHistory(r.Context(), before)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]any{"items": items})
}
func (a *aegissAPI) downloadDelivery(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	goal, ok := aegissID(w, r, "goal")
	if !ok {
		return
	}
	fact, ok := aegissID(w, r, "fact")
	if !ok {
		return
	}
	name, data, err := a.store.ExplorationGraph(id).Delivery(r.Context(), goal, fact)
	if err != nil || !validTaskPath(name) {
		aegissError(w, 404, "delivery_not_found")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)}))
	_, _ = w.Write(data)
}
func (a *aegissAPI) decideGoal(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	goal, ok := aegissID(w, r, "goal")
	if !ok {
		return
	}
	var req struct {
		Version int   `json:"version"`
		Approve *bool `json:"approve"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Approve == nil || req.Version < 1 {
		aegissError(w, 422, "decision_and_version_required")
		return
	}
	ctx := execution.WithTaskReports(r.Context(), a.dataDir, a.engine.Sandbox)
	if err := a.store.ExplorationGraph(id).DecideGoal(ctx, goal, req.Version, *req.Approve); err != nil {
		aegissError(w, 409, "stale_proof_or_changed_delivery")
		return
	}
	if a.live != nil {
		a.live.Wake(id, agentrt.TriggerEvent{Kind: "hint", Detail: "Operator decision on goal " + strconv.FormatInt(goal, 10) + " approved=" + strconv.FormatBool(*req.Approve)})
	}
	if a.broadcaster != nil {
		a.broadcaster.PublishStatus(expStreamKey(id), StreamStatus{Status: "open"})
	}
	aegissJSON(w, 200, map[string]bool{"approved": *req.Approve})
}

func (a *aegissAPI) reviewReceipt(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	receipt, ok := aegissID(w, r, "receipt")
	if !ok {
		return
	}
	var req struct {
		Revision int64 `json:"revision"`
		Applied  *bool `json:"applied"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Revision < 1 || req.Applied == nil {
		aegissError(w, 422, "revision_and_observation_required")
		return
	}
	if err := a.store.ExplorationGraph(id).ReviewInterrupt(r.Context(), req.Revision, receipt, *req.Applied); err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]bool{"reviewed": true})
}
