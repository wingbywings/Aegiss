package runtimeapi

import (
	"errors"
	"net/http"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func (a *aegissAPI) chatAgents(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := a.store.GetProject(ctx, project); err != nil {
		aegissStoreError(w, err)
		return
	}
	key := r.PathValue("key")
	var err error
	switch r.Method {
	case http.MethodGet:
		var items []db.ChatAgent
		items, err = a.store.ListChatAgents(ctx, project)
		if err == nil {
			aegissJSON(w, 200, map[string]any{"items": items})
			return
		}
	case http.MethodDelete:
		err = a.store.DeleteChatAgent(ctx, project, key)
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	default:
		var item db.ChatAgent
		if !aegissDecode(w, r, &item) {
			return
		}
		if key != "" && key != item.Key {
			aegissError(w, 400, "invalid_chat_agent")
			return
		}
		if item.LLMProfileID != nil {
			profile, e := a.store.GetLLMProfile(ctx, *item.LLMProfileID)
			if e != nil {
				aegissStoreError(w, e)
				return
			}
			if profile == nil || profile.Disabled {
				aegissError(w, 400, "invalid_profile")
				return
			}
		}
		item, err = a.store.SaveChatAgent(ctx, project, item, r.Method == http.MethodPost)
		if err == nil {
			status := http.StatusOK
			if r.Method == http.MethodPost {
				status = http.StatusCreated
			}
			aegissJSON(w, status, item)
			return
		}
	}
	switch {
	case errors.Is(err, db.ErrInvalidChatAgent):
		aegissError(w, 400, "invalid_chat_agent")
	case errors.Is(err, db.ErrAegissConflict):
		aegissError(w, 409, "agent_key_taken")
	default:
		aegissStoreError(w, err)
	}
}
