package runtimeapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

const workbenchRoot = "/api/v1/projects/{project}/workbench/tasks"

func (a *aegissAPI) registerWorkbench(mux *http.ServeMux) {
	a.registerAutomation(mux)
	a.registerExtensions(mux)
	for _, path := range []string{"", "/{key}", "/{key}/executions", "/{key}/triggers"} {
		mux.HandleFunc("GET "+workbenchRoot+path, a.auth(func(w http.ResponseWriter, r *http.Request) { a.workbenchRead(w, r, path) }))
	}
	mux.HandleFunc("POST "+workbenchRoot+"/workspace-usage", a.auth(a.refreshWorkbenchWorkspaceUsage))
	mux.HandleFunc("POST "+workbenchRoot+"/react", a.auth(a.withWorkspace(a.createExploration)))
	mux.HandleFunc("POST "+workbenchRoot+"/{key}/executions/{execution}/{action}", a.auth(a.workbenchControl))
	mux.HandleFunc("DELETE "+workbenchRoot+"/{key}/executions/{execution}", a.auth(a.deleteWorkbenchExecution))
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
		a.attachWorkbenchTaskWorkspaceBytes(ctx, tasks, false)
		aegissJSON(w, 200, map[string]any{"tasks": tasks})
	case "/{key}/executions":
		executions, err := a.store.WorkbenchExecutions(ctx, p, key)
		if workbenchError(w, err) {
			return
		}
		a.attachWorkbenchExecutionWorkspaceBytes(ctx, executions, false)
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
		items := []db.WorkbenchTask{task}
		a.attachWorkbenchTaskWorkspaceBytes(ctx, items, false)
		aegissJSON(w, 200, items[0])
	}
}

func (a *aegissAPI) refreshWorkbenchWorkspaceUsage(w http.ResponseWriter, r *http.Request) {
	p, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if _, ok = aegissRequestKey(w, r); !ok {
		return
	}
	ctx := r.Context()
	tasks, err := a.store.WorkbenchTasks(ctx, p)
	if workbenchError(w, err) {
		return
	}
	explorations, err := a.store.ListExplorations(ctx, p)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	ids := make([]int64, 0, len(explorations)+len(tasks))
	for _, exp := range explorations {
		if exp != nil {
			ids = append(ids, exp.ID)
		}
	}
	a.workspaceBytesByID(ctx, ids, true)
	a.attachWorkbenchTaskWorkspaceBytes(ctx, tasks, false)
	w.Header().Set("Cache-Control", "no-store")
	aegissJSON(w, 200, map[string]any{"tasks": tasks})
}

func workbenchTaskRootID(key string) (int64, bool) {
	raw, ok := strings.CutPrefix(key, "react:")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0
}

func (a *aegissAPI) attachWorkbenchTaskWorkspaceBytes(ctx context.Context, tasks []db.WorkbenchTask, refresh bool) {
	ids := make([]int64, 0, len(tasks)*2)
	for i := range tasks {
		if id, ok := workbenchTaskRootID(tasks[i].Key); ok {
			ids = append(ids, id)
		}
		if exec := tasks[i].LatestExecution; exec != nil && exec.ExplorationID != nil {
			ids = append(ids, *exec.ExplorationID)
		}
	}
	sizes := a.workspaceBytesByID(ctx, ids, refresh)
	for i := range tasks {
		if id, ok := workbenchTaskRootID(tasks[i].Key); ok {
			tasks[i].WorkspaceBytes = workspaceBytesPtr(sizes[id])
		}
		if exec := tasks[i].LatestExecution; exec != nil && exec.ExplorationID != nil {
			exec.WorkspaceBytes = workspaceBytesPtr(sizes[*exec.ExplorationID])
		}
	}
}

func (a *aegissAPI) attachWorkbenchExecutionWorkspaceBytes(ctx context.Context, executions []db.WorkbenchExecution, refresh bool) {
	ids := make([]int64, 0, len(executions))
	for i := range executions {
		if executions[i].ExplorationID != nil {
			ids = append(ids, *executions[i].ExplorationID)
		}
	}
	sizes := a.workspaceBytesByID(ctx, ids, refresh)
	for i := range executions {
		if executions[i].ExplorationID != nil {
			executions[i].WorkspaceBytes = workspaceBytesPtr(sizes[*executions[i].ExplorationID])
		}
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

func (a *aegissAPI) deleteWorkbenchExecution(w http.ResponseWriter, r *http.Request) {
	p, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	a.live.lifecycle.Lock()
	defer a.live.lifecycle.Unlock()
	ctx := r.Context()
	sb := a.activeSandbox()
	var files deletionFiles
	var owner int64
	hooks := db.DeletionHooks{
		Stop: func(scope db.DeletionScope) error {
			owner = scope.Project
			a.live.stopForDeletion(scope)
			return ctx.Err()
		},
		Stage: func(scope db.DeletionScope) error {
			if err := removeSandboxes(ctx, sb, scope); err != nil {
				return err
			}
			return files.stage(a.dataDir, sb.Config().DataDir, scope)
		},
	}
	err := a.store.DeleteWorkbenchExecution(ctx, p, r.PathValue("key"), r.PathValue("execution"), hooks)
	cleanupErr := files.finish(err == nil)
	if err != nil {
		var blockers db.DeletionBlockers
		if errors.As(err, &blockers) {
			aegissJSON(w, http.StatusConflict, map[string]any{"code": "task_running", "message": blockers.Error(), "blockers": blockers})
			return
		}
		if workbenchError(w, err) {
			return
		}
		return
	}
	if owner != 0 {
		a.broadcaster.PublishGlobal(GlobalEvent{Type: "exploration_status", ProjectID: owner, Status: "deleted"})
	}
	aegissJSON(w, 200, map[string]any{"deleted": r.PathValue("execution"), "cleanup_failed": cleanupErr != nil})
}
