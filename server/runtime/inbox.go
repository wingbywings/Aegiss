package runtimeapi

import (
	"net/http"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func (a *aegissAPI) inbox(w http.ResponseWriter, r *http.Request) {
	var project int64
	if r.PathValue("project") != "" {
		id, ok := aegissID(w, r, "project")
		if !ok {
			return
		}
		project = id
	}
	if r.Method == http.MethodPost {
		id, ok := aegissID(w, r, "item")
		if !ok {
			return
		}
		item, err := a.store.ReadInbox(r.Context(), project, id)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, http.StatusOK, item)
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	items, err := a.store.ListInbox(r.Context(), project, after, r.URL.Query().Get("unread") == "1", aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, items, func(item db.InboxItem) int64 { return item.ID })
}
