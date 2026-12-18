package runtimeapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"slices"
	"strconv"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

var eventKinds = []string{"file", "git", "database", "metric", "webhook", "upstream", "user", "experiment"}

func (a *aegissAPI) projectObjectives(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodGet {
		if r.PathValue("objective") != "" {
			id, ok := aegissID(w, r, "objective")
			if !ok {
				return
			}
			item, err := a.store.GetObjective(ctx, project, id)
			if err != nil {
				aegissStoreError(w, err)
				return
			}
			fires, err := a.store.ObjectiveFires(ctx, project, id)
			if err != nil {
				aegissStoreError(w, err)
				return
			}
			aegissResource(w, http.StatusOK, item.Revision, map[string]any{"objective": item, "fires": fires})
			return
		}
		after, ok := aegissCursor(w, r)
		if !ok {
			return
		}
		items, err := a.store.ListObjectives(ctx, project, after, aegissPageSize+1)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissPage(w, items, func(item db.Objective) int64 { return item.ID })
		return
	}
	if r.Method == http.MethodPatch {
		id, ok := aegissID(w, r, "objective")
		if !ok {
			return
		}
		revision, ok := aegissExpected(w, r)
		if !ok {
			return
		}
		var input struct {
			State string `json:"state"`
			*db.Objective
		}
		if !aegissDecode(w, r, &input) {
			return
		}
		if input.Objective != nil && input.Schedule != nil {
			if input.State != "" || !boundedText(input.Name, 160) || !input.Schedule.Valid() {
				aegissError(w, 422, "invalid_schedule")
				return
			}
			item, err := a.store.Reschedule(ctx, db.Objective{Project: project, ID: id, Revision: revision, Schedule: input.Schedule, Name: input.Name})
			if err != nil {
				aegissStoreError(w, err)
				return
			}
			aegissResource(w, 200, item.Revision, item)
			return
		}
		if input.State != "active" && input.State != "paused" && input.State != "closed" {
			aegissError(w, http.StatusUnprocessableEntity, "invalid_objective_state")
			return
		}
		item, err := a.store.ControlObjective(ctx, project, id, revision, input.State)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissResource(w, http.StatusOK, item.Revision, item)
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	var input db.Objective
	if !aegissDecode(w, r, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Schedule != nil {
		if input.Schedule.Misfire == "" {
			input.Schedule.Misfire = "latest"
		}
		if input.Schedule.WindowMinutes == 0 {
			input.Schedule.WindowMinutes = 60
		}
	}

	valid := boundedText(input.Name, 160) && input.Task > 0 && input.TaskRevision > 0 &&
		(input.Schedule == nil || input.Schedule.Valid())
	switch input.Kind {
	case "schedule":
		valid = valid && input.Schedule != nil && input.EventKind == "" && input.EventSource == ""
	case "event":
		valid = valid && slices.Contains(eventKinds, input.EventKind) && boundedText(input.EventSource, 160)
		if input.EventKind == "upstream" {
			from, found := strings.CutPrefix(input.EventSource, "task:")
			task, err := strconv.ParseInt(from, 10, 64)
			valid = valid && found && err == nil && task > 0 && from == strconv.FormatInt(task, 10) && task != input.Task
			if valid {
				if _, err := a.store.GetProjectTask(ctx, project, task); err != nil {
					aegissStoreError(w, err)
					return
				}
			}
		}
	default:
		valid = false
	}
	if !valid {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_objective")
		return
	}
	if _, err := a.store.GetProject(ctx, project); err != nil {
		aegissStoreError(w, err)
		return
	}
	// Only the owner-provided definition is hashed and stored.
	input = db.Objective{Task: input.Task, TaskRevision: input.TaskRevision, Name: input.Name, Kind: input.Kind,
		EventKind: input.EventKind, EventSource: input.EventSource, Schedule: input.Schedule}
	item, err := a.store.CreateObjective(ctx, project, input, key)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, http.StatusCreated, item.Revision, item)
}

func (a *aegissAPI) ingestEvent(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	webhook := strings.HasPrefix(r.URL.Path, "/api/v1/webhooks/")
	if webhook {
		ip := clientIP(r, a.trustProxy)
		if blocked, retryAfter := a.tokenFailLimiter.IsBlocked(ip); blocked {
			writeRateLimited(w, retryAfter)
			return
		}
		raw, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		token := sha256.Sum256([]byte(raw))
		expected, enabled := a.webhooks[project]
		if !found || !enabled || subtle.ConstantTimeCompare(token[:], expected[:]) != 1 {
			a.tokenFailLimiter.RecordFailure(ip)
			aegissError(w, http.StatusUnauthorized, "webhook_token_required")
			return
		}
	}
	var in struct {
		Kind    string `json:"kind,omitempty"`
		Source  string `json:"source"`
		Key     string `json:"event_id"`
		Version string `json:"version"`
	}
	if !aegissDecodeLimit(w, r, &in, 8192) {
		return
	}
	if webhook && in.Kind == "" {
		in.Kind = "webhook"
	}
	if !slices.Contains(eventKinds, in.Kind) || in.Kind == "upstream" || (webhook && in.Kind != "webhook") ||
		!boundedText(in.Source, 160) || !boundedText(in.Key, 160) || !boundedText(in.Version, 256) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_project_event")
		return
	}
	item, err := a.store.SubmitProjectEvent(r.Context(), project, db.ProjectEvent{Kind: in.Kind, Source: in.Source, Key: in.Key, Version: in.Version})
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusCreated, item)
}
