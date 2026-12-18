package runtimeapi

import (
	"net/http"
)

func (a *aegissAPI) gitDirectReceipt(w http.ResponseWriter, r *http.Request) {
	workspace, ok := a.gitWorkspace(w, r)
	if !ok {
		return
	}
	id, ok := aegissID(w, r, "write")
	if !ok {
		return
	}
	receipt, err := a.store.GetGitDirect(r.Context(), workspace, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	aegissJSON(w, http.StatusOK, receipt)
}
