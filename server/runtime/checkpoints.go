package runtimeapi

import (
	"net/http"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func (a *aegissAPI) checkpoints(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		after, ok := aegissCursor(w, r)
		if !ok {
			return
		}
		items, err := a.store.ListRunCheckpoints(r.Context(), project, run, after, aegissPageSize+1)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissPage(w, items, func(item db.Checkpoint) int64 { return item.ID })
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	revision, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	item, err := a.store.CreateRunCheckpoint(r.Context(), project, run, int64(revision), key)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusCreated, item)
}

func (a *aegissAPI) replayCheckpoint(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	checkpoint, ok := aegissID(w, r, "checkpoint")
	if !ok {
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	item, err := a.store.ReplayCheckpoint(r.Context(), project, run, checkpoint, key)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, http.StatusCreated, int(item.Revision), item)
}
