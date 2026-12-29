package runtimeapi

import (
	"context"
	"log"
	"net/http"
	"time"
)

func (a *aegissAPI) artifactGit(w http.ResponseWriter, r *http.Request) {
	p, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	mode := r.PathValue("mode")
	switch mode {
	case "dry-run", "apply", "verify":
	default:
		aegissError(w, 404, "unknown_git_action")
		return
	}
	report, err := a.store.ArtifactGit(r.Context(), a.dataDir, p, mode)
	if err == nil && mode == "apply" {
		err = a.store.RebuildGitRefs(r.Context(), a.dataDir, p)
	}
	if err != nil {
		aegissError(w, 409, "artifact_projection_failed")
		return
	}
	aegissJSON(w, 200, report)
}

func (le *LiveEngine) RunArtifactGit(ctx context.Context) {
	if le == nil || le.store == nil {
		return
	}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		ids, err := le.store.PendingGitProjects(ctx)
		if err != nil && ctx.Err() == nil {
			log.Print("[library] failed to list pending Git events")
		}
		for _, p := range ids {
			le.lifecycle.RLock()
			_, err := le.store.ArtifactGit(ctx, le.engine.Load().DataDir, p, "sync")
			le.lifecycle.RUnlock()
			if err != nil && ctx.Err() == nil {
				log.Printf("[library] project %d Git projection pending: %v", p, err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
