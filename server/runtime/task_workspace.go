package runtimeapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"strconv"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func (a *aegissAPI) workspaceRoutes(mux *http.ServeMux) {
	for _, route := range []string{"GET /api/v1/tasks", "GET /api/v1/records/{kind}"} {
		mux.HandleFunc(route, a.auth(a.deskIndex))
	}
	for _, method := range []string{"GET", "PUT"} {
		mux.HandleFunc(method+" /api/v1/task-preferences", a.auth(a.preferences))
	}
	mux.HandleFunc("PATCH /api/v1/projects/{project}/tasks/{task}/manage", a.auth(a.editTask))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/files.zip", a.auth(a.taskZip))
	mux.HandleFunc("POST /api/v1/projects/{project}/runs/{run}/agents/{session}/segment", a.auth(a.segment))
	for _, route := range []string{"GET /api/v1/projects/{project}/threads", "GET /api/v1/projects/{project}/threads/{thread}", "DELETE /api/v1/projects/{project}/threads/{thread}"} {
		mux.HandleFunc(route, a.auth(a.threads))
	}
}
func (a *aegissAPI) deskIndex(w http.ResponseWriter, r *http.Request) {
	var project int64
	if val := r.URL.Query().Get("project"); val != "" {
		id, err := strconv.ParseInt(val, 10, 64)
		if err != nil || id < 1 {
			aegissError(w, 400, "invalid_project")
			return
		}
		project = id
	}
	if kind := r.PathValue("kind"); kind != "" {
		rows, err := a.store.DeskRecords(r.Context(), project, kind)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, 200, rows)
		return
	}
	cursor, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	rows, err := a.store.TaskIndex(r.Context(), project, cursor, aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, rows, func(row json.RawMessage) int64 {
		var item struct {
			ID int64 `json:"id,string"`
		}
		_ = json.Unmarshal(row, &item)
		return item.ID
	})
}
func (a *aegissAPI) preferences(w http.ResponseWriter, r *http.Request) {
	var value *db.TaskPreferences
	if r.Method == "PUT" {
		value = &db.TaskPreferences{}
		if !aegissDecodeLimit(w, r, value, 1<<20) {
			return
		}
		valid := value.Max >= 0 && value.Max <= 1000 && value.Categories != nil && value.Templates != nil && len(value.Templates) <= 200 && len(value.Categories) <= 500
		for _, t := range value.Templates {
			valid = valid && boundedText(t.Name, 120) && boundedText(t.Goal, 12000) && boundedText(t.Description, 12000) && t.Workers >= 0 && t.Workers <= 2
		}
		for _, c := range value.Categories {
			valid = valid && boundedText(c, 120)
		}
		if !valid {
			aegissError(w, 422, "invalid_preferences")
			return
		}
	}
	item, err := a.store.Preferences(r.Context(), value)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, item)
}
func (a *aegissAPI) validOptions(name, remark, category string, chain []string, timeout int) bool {
	if len(name) > 480 || len(category) > 480 || len(remark) > 12000 || timeout < 0 || timeout > 525600 || len(chain) > 32 {
		return false
	}
	allowed := map[string]bool{}
	for _, m := range a.engine.AvailableModels() {
		allowed[m.Name] = true
	}
	for _, name := range chain {
		if !allowed[name] {
			return false
		}
		delete(allowed, name)
	}
	return true
}
func (a *aegissAPI) editTask(w http.ResponseWriter, r *http.Request) {
	p, id, ok := aegissPair(w, r, "task")
	if !ok {
		return
	}
	ver, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	var v db.TaskEdit
	if !aegissDecode(w, r, &v) {
		return
	}
	if !a.validOptions(v.Name, v.Remark, v.Category, v.Chain, v.Timeout) {
		aegissError(w, 422, "invalid_task_options")
		return
	}
	if v.Chain == nil {
		v.Chain = []string{}
	}
	if err := a.store.EditTask(r.Context(), p, id, ver, v); err != nil {
		var blocker *db.TaskRunConflict
		if errors.As(err, &blocker) {
			aegissJSON(w, http.StatusConflict, map[string]any{
				"code": "task_run_open", "message": blocker.Error(), "blocking_run": blocker,
			})
			return
		}
		aegissStoreError(w, err)
		return
	}
	w.WriteHeader(204)
}
func (a *aegissAPI) threads(w http.ResponseWriter, r *http.Request) {
	p, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if r.PathValue("thread") == "" {
		rows, err := a.store.Threads(r.Context(), p)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, 200, rows)
		return
	}
	id, ok := aegissID(w, r, "thread")
	if !ok {
		return
	}
	item, err := a.store.Thread(r.Context(), p, id, r.Method == "DELETE")
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, item)
}
func (a *aegissAPI) segment(w http.ResponseWriter, r *http.Request) {
	p, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	id, ok := aegissID(w, r, "session")
	if !ok {
		return
	}
	item, err := a.store.NewMain(r.Context(), p, run, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 201, item)
}
func (a *aegissAPI) taskZip(w http.ResponseWriter, r *http.Request) {
	p, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	items, err := a.store.ListRunArtifacts(r.Context(), p, run)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	var total int64
	write := func(dir, name string, data []byte) bool {
		total += int64(len(data))
		if total > 128<<20 || path.Base(name) != name || name == "." || name == ".." || strings.ContainsAny(name, "\\:") {
			return false
		}
		f, err := z.Create(dir + "/" + name)
		if err != nil {
			return false
		}
		_, err = f.Write(data)
		return err == nil
	}
	if r.URL.Query().Get("folder") != "inputs" {
		for _, item := range items {
			data, err := execution.ReadArtifact(a.dataDir, p, run, item)
			if err != nil || !write("outputs", item.Name, data) {
				aegissError(w, 409, "archive_unavailable")
				return
			}
		}
	}
	if r.URL.Query().Get("folder") != "outputs" {
		raw, err := a.store.RunActivity(r.Context(), p, run)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		var activity struct{ Inputs []db.ProjectUpload }
		if json.Unmarshal(raw, &activity) != nil {
			aegissError(w, 409, "invalid_manifest")
			return
		}
		for _, input := range activity.Inputs {
			u, file, err := a.store.GetProjectUpload(r.Context(), p, input.ID)
			if err != nil || input.SHA256 != u.SHA256 {
				aegissError(w, 409, "invalid_input")
				return
			}
			data, err := execution.ReadProjectUpload(a.dataDir, p, file, u, maxAegissUpload)
			if err != nil || !write("inputs", strconv.FormatInt(u.ID, 10)+"-"+input.Name, data) {
				aegissError(w, 409, "archive_unavailable")
				return
			}
		}
	}
	if err := z.Close(); err != nil {
		aegissError(w, 500, "archive_failed")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename=run-"+strconv.FormatInt(run, 10)+".zip")
	_, _ = buf.WriteTo(w)
}
