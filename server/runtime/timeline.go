package runtimeapi

import (
	"encoding/json"
	"net/http"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func (a *aegissAPI) runActivity(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	redact, err := a.store.ProjectTextRedactor(r.Context(), a.vault, project)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	var raw json.RawMessage
	if r.URL.Query().Get("turns") == "1" {
		raw, err = a.conversations(r, project, run, redact)
	} else {
		raw, err = a.store.RunActivity(r.Context(), project, run)
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	safe, err := credential.RedactJSONStrings(raw, redact)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	aegissJSON(w, http.StatusOK, json.RawMessage(safe))
}

func (a *aegissAPI) conversations(r *http.Request, project, run int64, redact func(string) string) (json.RawMessage, error) {
	turns := make(map[string]execution.TurnSummary)

	raw, err := a.store.RunConversations(r.Context(), project, run, func(id, reply, reason string) {
		turns[id] = execution.SummarizeTurn(reply, reason, redact)
	})
	if err != nil {
		return nil, err
	}
	var feed map[string]json.RawMessage
	if err := json.Unmarshal(raw, &feed); err != nil {
		return nil, err
	}
	if feed["turns"], err = json.Marshal(turns); err != nil {
		return nil, err
	}
	return json.Marshal(feed)
}

func (a *aegissAPI) timeline(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	ctx := r.Context()
	current, err := a.store.GetProjectRun(ctx, project, run)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	after, err := aegissEventCursor(r, run)
	if err != nil || after < 0 || after > current.LastSeq {
		aegissError(w, http.StatusBadRequest, "invalid_event_cursor")
		return
	}
	events, err := a.store.RunEvents(ctx, project, run, after, 101)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	redact, err := a.store.ProjectTextRedactor(ctx, a.vault, project)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	type event struct {
		db.RunEvent
		Kind string `json:"kind"`
	}
	more := len(events) > 100
	if more {
		events = events[:100]
	}
	items := make([]event, 0, len(events))
	for _, item := range events {
		raw, err := credential.RedactJSONStrings(item.Payload, redact)
		if err != nil {
			raw = json.RawMessage(`{}`)
		}
		item.Payload = raw
		items = append(items, event{RunEvent: item, Kind: item.Kind})
		after = item.Seq
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items, "after": after, "more": more})
}
