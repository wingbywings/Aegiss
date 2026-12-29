package runtimeapi

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
)

const workbenchRoot = "/api/v1/projects/{project}/workbench/tasks"

func (a *aegissAPI) registerWorkbench(mux *http.ServeMux) {
	a.registerAutomation(mux)
	a.registerExtensions(mux)
	for _, path := range []string{"", "/{key}", "/{key}/executions", "/{key}/triggers"} {
		mux.HandleFunc("GET "+workbenchRoot+path, a.auth(func(w http.ResponseWriter, r *http.Request) { a.workbenchRead(w, r, path) }))
	}
	mux.HandleFunc("POST "+workbenchRoot+"/react", a.auth(a.withWorkspace(a.createExploration)))
	mux.HandleFunc("POST "+workbenchRoot+"/research", a.auth(a.withWorkspace(a.createResearch)))
	mux.HandleFunc("POST "+workbenchRoot+"/{key}/executions/{execution}/{action}", a.auth(a.workbenchControl))
}

func workbenchError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sql.ErrNoRows) {
		aegissError(w, 404, "not_found")
	} else {
		aegissStoreError(w, err)
	}
	return true
}
func (a *aegissAPI) workbenchRead(w http.ResponseWriter, r *http.Request, path string) {
	p, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	key := r.PathValue("key")
	w.Header().Set("Cache-Control", "no-store")
	switch path {
	case "":
		tasks, err := a.store.WorkbenchTasks(ctx, p)
		if workbenchError(w, err) {
			return
		}
		aegissJSON(w, 200, map[string]any{"tasks": tasks})
	case "/{key}/executions":
		executions, err := a.store.WorkbenchExecutions(ctx, p, key)
		if workbenchError(w, err) {
			return
		}
		aegissJSON(w, 200, map[string]any{"executions": executions})
	default:
		task, err := a.store.WorkbenchTask(ctx, p, key)
		if workbenchError(w, err) {
			return
		}
		if path == "/{key}/triggers" {
			aegissJSON(w, 200, map[string]any{"triggers": task.Triggers})
			return
		}
		aegissJSON(w, 200, task)
	}
}

// A task and execution key together identify exactly one existing runtime.
// Keep all revision, pause and approval checks in the legacy control handlers.
func (a *aegissAPI) workbenchControl(w http.ResponseWriter, r *http.Request) {
	p, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	items, err := a.store.WorkbenchExecutions(r.Context(), p, r.PathValue("key"))
	if workbenchError(w, err) {
		return
	}
	for _, item := range items {
		if item.Key != r.PathValue("execution") || item.ExplorationID == nil {
			continue
		}
		r.SetPathValue("id", strconv.FormatInt(*item.ExplorationID, 10))
		switch r.PathValue("action") {
		case "pause":
			a.pauseExploration(w, r)
		case "resume":
			a.withWorkspace(a.resumeExploration)(w, r)
		case "cancel":
			a.cancelExploration(w, r)
		case "restart":
			a.withWorkspace(a.restartExploration)(w, r)
		default:
			aegissError(w, 404, "unknown_action")
		}
		return
	}
	aegissError(w, 404, "not_found")
}
