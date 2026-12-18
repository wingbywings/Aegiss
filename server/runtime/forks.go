package runtimeapi

import (
	"crypto/sha256"
	"net/http"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func (a *aegissAPI) forks(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodGet {
		items, err := a.store.ListForks(ctx, project, run)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		parent, err := a.store.ParentFork(ctx, project, run)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, http.StatusOK, map[string]any{"items": items, "parent": parent})
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	var body struct {
		Checkpoint int64 `json:"checkpoint_id,string"`
	}
	if !aegissDecode(w, r, &body) {
		return
	}
	if body.Checkpoint <= 0 {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_checkpoint")
		return
	}
	branch, err := a.store.ForkRun(ctx, project, run, body.Checkpoint, key, func(artifact db.RunArtifact) error {
		_, err := execution.ReadArtifact(a.dataDir, project, run, artifact)
		return err
	})
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, http.StatusCreated, int(branch.Revision), branch)
}

func (a *aegissAPI) takeover(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	ctx := r.Context()
	cookie, _ := r.Cookie(aegissSessionCookie)
	holder := sha256.Sum256([]byte(cookie.Value))
	if r.Method == http.MethodGet {
		lease, err := a.store.CurrentTakeover(ctx, project, run, holder[:])
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		inputs, err := a.store.ListTakeoverInputs(ctx, project, run)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, http.StatusOK, map[string]any{"lease": lease, "inputs": inputs})
		return
	}
	if r.PathValue("lease") != "" {
		lease, ok := aegissID(w, r, "lease")
		if !ok {
			return
		}
		if r.Method == http.MethodDelete {
			if err := a.store.ReleaseTakeover(ctx, project, run, lease, holder[:]); err != nil {
				aegissStoreError(w, err)
				return
			}
		} else {
			var body struct {
				Text string `json:"text"`
			}
			if !aegissDecode(w, r, &body) {
				return
			}
			if !boundedText(strings.TrimSpace(body.Text), 3000) {
				aegissError(w, http.StatusUnprocessableEntity, "invalid_takeover_input")
				return
			}
			clean, err := a.store.RedactProjectText(ctx, a.vault, project, body.Text)
			if err != nil {
				aegissStoreError(w, err)
				return
			}
			if err := a.store.AddTakeoverInput(ctx, project, run, lease, holder[:], clean); err != nil {
				aegissStoreError(w, err)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	revision, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if !aegissDecode(w, r, &body) {
		return
	}
	if !boundedText(strings.TrimSpace(body.Reason), 3000) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_takeover_reason")
		return
	}
	reason, err := a.store.RedactProjectText(ctx, a.vault, project, body.Reason)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	lease, err := a.store.AcquireTakeover(ctx, project, run, int64(revision), holder[:], reason, key)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusCreated, lease)
}
