package runtimeapi

import (
	"database/sql"
	"errors"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/artifactgit"
	"github.com/wingbywings/Aegiss/internal/execution"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

func (a *aegissAPI) registerGitViews(mux *http.ServeMux, root string) {
	for _, v := range []string{"tree", "history", "diff", "proposals/{id}/snapshot", "export", "restore", "tag", "proposals", "proposals/{id}/merge", "proposals/{id}/reject"} {
		method := "POST "
		switch v {
		case "tree", "history", "diff", "proposals/{id}/snapshot", "export":
			method = "GET "
		}
		mux.HandleFunc(method+root+v, a.auth(a.withWorkspace(func(w http.ResponseWriter, r *http.Request) { a.gitView(w, r, v) })))
	}
}
func (a *aegissAPI) gitView(w http.ResponseWriter, r *http.Request, action string) {
	p, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	fail := func(err error) bool {
		if err == nil {
			return false
		}
		switch {
		case errors.Is(err, sql.ErrNoRows):
			aegissError(w, 404, "not_found")
		case errors.Is(err, db.ErrArtifactKind):
			aegissError(w, 422, "invalid_or_excluded_artifact")
		default:
			aegissError(w, 409, "git_conflict_or_unavailable")
		}
		return true
	}
	query := func(k string) int64 { v, _ := strconv.ParseInt(r.URL.Query().Get(k), 10, 64); return v }
	w.Header().Set("Cache-Control", "no-store")
	switch action {
	case "history", "tree":
		head, events, err := a.store.GitHistory(ctx, p, query("before"), action == "tree")
		if fail(err) {
			return
		}
		proposals, err := a.store.GitProposals(ctx, p)
		if fail(err) {
			return
		}
		aegissJSON(w, 200, map[string]any{"head": head, "events": events, "proposals": proposals})
		return
	case "diff":
		diff, err := a.store.GitDiff(ctx, p, query("from"), query("to"), query("proposal"))
		if fail(err) {
			return
		}
		aegissJSON(w, 200, map[string]string{"diff": diff})
		return
	case "proposals/{id}/snapshot":
		id, ok := aegissID(w, r, "id")
		if !ok {
			return
		}
		item, b, err := a.store.GitProposalData(ctx, p, id)
		if fail(err) {
			return
		}
		w.Header().Set("Content-Disposition", "attachment; filename=proposal-"+strconv.FormatInt(id, 10)+".bin")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Content-SHA256", item.Digest)
		_, _ = w.Write(b)
		return
	case "export":
		head, err := artifactgit.Head(ctx, a.dataDir, p)
		if err != nil || head == "" {
			if _, applyErr := a.store.ArtifactGit(ctx, a.dataDir, p, "apply"); fail(applyErr) {
				return
			}
			if fail(a.store.RebuildGitRefs(ctx, a.dataDir, p)) {
				return
			}
		}
		if _, err := a.store.ArtifactGit(ctx, a.dataDir, p, "verify"); fail(err) {
			return
		}
		tmp, err := os.MkdirTemp("", "domain-export-*")
		if fail(err) {
			return
		}
		defer os.RemoveAll(tmp)
		file := filepath.Join(tmp, "history.bundle")
		if fail(artifactgit.Bundle(ctx, a.dataDir, p, file)) {
			return
		}
		w.Header().Set("Content-Disposition", "attachment; filename=history.bundle")
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeFile(w, r, file)
		return
	}
	var req struct {
		Name     string `json:"name"`
		Path     string `json:"path"`
		Task     int64  `json:"task"`
		Artifact int64  `json:"artifact_id"`
		Seq      int64  `json:"seq"`
		Main     string `json:"expected_main"`
		Branch   string `json:"expected_branch"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if head, err := artifactgit.Head(ctx, a.dataDir, p); err != nil || head == "" {
		if _, err := a.store.ArtifactGit(ctx, a.dataDir, p, "apply"); fail(err) {
			return
		}
		if fail(a.store.RebuildGitRefs(ctx, a.dataDir, p)) {
			return
		}
	} else if _, err := a.store.ArtifactGit(ctx, a.dataDir, p, "apply"); fail(err) {
		return
	}
	switch action {
	case "tag":
		if fail(a.store.TagArtifact(ctx, a.dataDir, p, req.Seq)) {
			return
		}
	case "proposals":
		task, err := a.store.GetExploration(ctx, req.Task)
		if err != nil || task == nil || task.ProjectID != p {
			aegissError(w, 404, "not_found")
			return
		}
		if len(req.Name) > 256 || len(req.Path) > 1024 {
			fail(db.ErrArtifactKind)
			return
		}
		root := a.explorationWorkspaceRoot(req.Task)
		defer execution.LockWorkspace(root)()
		data, err := execution.ProposalFile(root, req.Path)
		if fail(err) {
			return
		}
		proposal, err := a.store.ProposeArtifact(ctx, a.dataDir, p, req.Task, req.Name, req.Path, data)
		if fail(err) {
			return
		}
		aegissJSON(w, 201, proposal)
		return
	case "restore":
		if fail(a.store.RestoreArtifact(ctx, p, req.Artifact, req.Main)) {
			return
		}
	default:
		id, ok := aegissID(w, r, "id")
		if !ok {
			return
		}
		if fail(a.store.ReviewArtifact(ctx, a.dataDir, p, id, req.Main, req.Branch, action == "proposals/{id}/merge")) {
			return
		}
	}
	a.syncDomainLibrary(ctx, p)
	_, err := a.store.ArtifactGit(ctx, a.dataDir, p, "sync")
	aegissJSON(w, 200, map[string]bool{"ok": true, "pending": err != nil})
}
