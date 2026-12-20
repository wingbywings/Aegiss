package runtimeapi

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func (a *aegissAPI) registerDomains(mux *http.ServeMux) {
	const root = "/api/v1/projects/{project}/"
	mux.HandleFunc("POST "+root+"files/upload", a.auth(a.withWorkspace(a.materialFile)))
	mux.HandleFunc("GET "+root+"files/reference", a.auth(a.materialFile))
	mux.HandleFunc("DELETE "+root+"files/reference", a.auth(a.materialFile))
	for _, verb := range []string{"GET", "PUT"} {
		mux.HandleFunc(verb+" "+root+"profile", a.auth(a.domainProfile))
	}
	mux.HandleFunc("DELETE "+root+"artifacts/{version}/reference", a.auth(a.withWorkspace(a.unpinArtifact)))
	for _, route := range []string{"GET " + root + "artifacts", "POST " + root + "artifacts", "GET " + root + "artifacts/{version}", "POST " + root + "artifacts/{version}/reference", "POST " + root + "artifacts/{version}/withdraw"} {
		mux.HandleFunc(route, a.auth(a.domainArtifacts))
	}
}
func (a *aegissAPI) domainProfile(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	var d db.DomainProfile
	var err error
	if r.Method == "GET" {
		d, err = a.store.DomainProfile(r.Context(), project)
	} else {
		if !aegissDecode(w, r, &d) {
			return
		}
		if d.Revision < 0 || len(d.Description)+len(d.Goal)+len(d.Rules) > 16384 || strings.ContainsRune(d.Description+d.Goal+d.Rules, 0) {
			aegissError(w, 422, "invalid_profile")
			return
		}
		d, err = a.store.SaveDomainProfile(r.Context(), project, d)
	}
	if err != nil {
		if err == db.ErrAegissStale {
			aegissError(w, 409, "stale_profile")
		} else {
			aegissStoreError(w, err)
		}
		return
	}
	aegissJSON(w, 200, d)
}

func (a *aegissAPI) domainArtifacts(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	if r.PathValue("version") == "" {
		if r.Method == "POST" {
			a.publishArtifact(w, r, project)
			return
		}
		query := r.URL.Query()
		task, _ := strconv.ParseInt(query.Get("task"), 10, 64)
		before, _ := strconv.ParseInt(query.Get("before"), 10, 64)
		kind := query.Get("kind")
		if kind != "" && kind != db.ArtifactMaterial && kind != db.ArtifactFile {
			aegissError(w, 422, "invalid_artifact_kind")
			return
		}
		items, err := a.store.DomainArtifactsByKind(ctx, project, task, strings.TrimSpace(query.Get("q")), query.Get("active_only") != "true", before, kind)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		if task > 0 {
			root := a.explorationWorkspaceRoot(task)
			for i := range items {
				if path := items[i].ImportedPath; path != "" {
					items[i].ImportMissing = !importedFilePresent(root, path)
				}
			}
		}
		aegissJSON(w, 200, map[string]any{"items": items})
		return
	}
	id, ok := aegissID(w, r, "version")
	if !ok {
		return
	}
	if strings.HasSuffix(r.URL.Path, "/withdraw") {
		if err := a.store.WithdrawDomainArtifact(ctx, project, id); err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, 200, map[string]any{"withdrawn": id})
		return
	}
	var req struct {
		Task int64 `json:"task"`
	}
	if r.Method == "POST" {
		if !aegissDecode(w, r, &req) {
			return
		}
		if req.Task < 1 {
			aegissError(w, 422, "invalid_task")
			return
		}
	}
	if r.Method == "GET" && r.URL.Query().Has("preview") {
		offset, err := strconv.Atoi(r.URL.Query().Get("preview"))
		if err != nil || offset < 0 {
			aegissError(w, 422, "invalid_offset")
			return
		}
		item, part, err := a.store.ReadDomainChunk(ctx, project, 0, id, true, offset, 32768)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		if item.TextSize == nil {
			aegissJSON(w, 200, map[string]any{"binary": true})
			return
		}
		next := offset + len(part)
		aegissJSON(w, 200, map[string]any{"text": string(part), "next_offset": next, "eof": next >= *item.TextSize})
		return
	}
	item, data, err := a.store.ReadDomainArtifact(ctx, project, req.Task, id, true)
	if errors.Is(err, db.ErrArtifactKind) {
		taskFileError(w, err)
		return
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if req.Task != 0 {
		aegissJSON(w, 200, item)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(item.Path)}))
	w.Write(data)
}

func (a *aegissAPI) unpinArtifact(w http.ResponseWriter, r *http.Request) {
	project, id, ok := projectVersion(w, r)
	if !ok {
		return
	}
	var req struct {
		Task             int64 `json:"task"`
		Revision         int64 `json:"revision"`
		RemoveDependency bool  `json:"remove_dependency"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Task <= 0 || req.Revision <= 0 {
		aegissError(w, 422, "invalid_task")
		return
	}
	edit, err := a.store.ReviseExploration(r.Context(), req.Task, db.ExplorationEdit{Expected: req.Revision, Unpin: &db.ArtifactUnpin{ProjectID: project, ArtifactID: id, RemoveDependency: req.RemoveDependency}})
	switch {
	case errors.Is(err, db.ErrAegissStale):
		aegissError(w, 409, "stale_revision")
	case errors.Is(err, db.ErrExplorationNotFound):
		aegissError(w, 404, "not_found")
	case err != nil:
		taskFileError(w, err)
	default:
		if edit.Replaced {
			a.applyExplorationEdit(edit)
		}
		aegissJSON(w, 200, map[string]any{"unreferenced": id, "revision": edit.Task.Revision, "dependency_removed": edit.Replaced})
	}
}

func (a *aegissAPI) publishArtifact(w http.ResponseWriter, r *http.Request, project int64) {
	var req struct {
		Kind        string `json:"kind"`
		RequireText bool   `json:"require_text"`
		Task        *int64 `json:"source_task"`
		Path        string `json:"source_path"`
		Name        string `json:"name"`
		Summary     string `json:"summary"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Kind != "" && req.Kind != db.ArtifactMaterial && req.Kind != db.ArtifactFile {
		aegissError(w, 422, "invalid_artifact_kind")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 256 || len(req.Summary) > 2048 || strings.ContainsRune(req.Name+req.Summary, 0) {
		aegissError(w, 422, "invalid_artifact")
		return
	}
	root := a.projectWorkspaceRoot(project)
	if req.Task != nil {
		exp, err := a.store.GetExploration(r.Context(), *req.Task)
		if err != nil || exp == nil || exp.ProjectID != project {
			aegissError(w, 404, "not_found")
			return
		}
		root = a.explorationWorkspaceRoot(*req.Task)
	}
	defer execution.LockWorkspace(root)()
	_, rel, err := resolveSafeWorkspacePath(root, req.Path)
	if err != nil || rel == "" {
		aegissError(w, 422, "invalid_file_path")
		return
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		aegissError(w, 404, "file_not_found")
		return
	}
	defer dir.Close()
	// Publish ordinary files only, never an alias to a hidden credential.
	for sub := rel; sub != "."; sub = path.Dir(sub) {
		st, e := dir.Lstat(sub)
		if e != nil || st.Mode()&os.ModeSymlink != 0 || (sub == rel && !st.Mode().IsRegular()) {
			aegissError(w, 422, "invalid_file_path")
			return
		}
	}
	f, err := dir.Open(rel)
	if err != nil {
		aegissError(w, 404, "file_not_found")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxWorkspaceDownloadBytes+1))
	if err != nil || len(data) > maxWorkspaceDownloadBytes {
		aegissError(w, 422, "invalid_artifact_size")
		return
	}
	item, code := a.publishDocument(r.Context(), project, db.DomainArtifact{Kind: req.Kind, Name: req.Name, Summary: req.Summary, Task: req.Task, Path: rel, Material: req.Task == nil}, data, req.RequireText)
	if code != "" {
		status := 422
		if code == "storage_error" {
			status = 500
		}
		aegissError(w, status, code)
		return
	}
	aegissJSON(w, 201, item)
}
