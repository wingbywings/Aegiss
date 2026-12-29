package runtimeapi

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/internal/sandbox"
)

// Serialize admission and workspace creation with deletion. Background turns
// do not hold this lock for their lifetime and can be cancelled independently.
func (a *aegissAPI) withWorkspace(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a.live.lifecycle.RLock()
		defer a.live.lifecycle.RUnlock()
		next(w, r)
	}
}

func (a *aegissAPI) deleteExploration(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	a.deleteResource(w, r, id, 0, 0)
}

func (a *aegissAPI) projectDeletionBlockers(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	items, err := a.store.ProjectDeletionBlockers(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	aegissJSON(w, 200, map[string]any{"items": items})
}

func (a *aegissAPI) deleteProject(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	var revision int
	if r.Header.Get("If-Match") != "" {
		revision, ok = aegissExpected(w, r)
		if !ok {
			return
		}
	}
	a.deleteResource(w, r, 0, id, revision)
}

func (a *aegissAPI) deleteResource(w http.ResponseWriter, r *http.Request, task, project int64, revision int) {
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
		ReadSkill: func(path string, upload db.ProjectUpload) ([]byte, error) {
			return execution.ReadProjectUpload(a.dataDir, project, path, upload, resource.MaxSkillArchive)
		},
		Stage: func(scope db.DeletionScope) error {
			if err := removeSandboxes(ctx, sb, scope); err != nil {
				return err
			}
			return files.stage(a.dataDir, sb.Config().DataDir, scope)
		},
	}
	var err error
	if project != 0 {
		err = a.store.DeleteProject(ctx, project, revision, hooks)
	} else {
		err = a.store.DeleteExploration(ctx, task, hooks)
	}
	cleanupErr := files.finish(err == nil)
	if cleanupErr != nil {
		log.Printf("deletion cleanup failed: %v", cleanupErr)
	}
	if err != nil {
		var blockers db.DeletionBlockers
		if errors.As(err, &blockers) {
			aegissJSON(w, http.StatusConflict, map[string]any{"code": "task_running", "message": blockers.Error(), "blockers": blockers})
			return
		}
		aegissStoreError(w, err)
		return
	}
	if task != 0 {
		a.broadcaster.PublishStatus(expStreamKey(task), StreamStatus{Status: "deleted"})
		a.broadcaster.PublishGlobal(GlobalEvent{Type: "exploration_status", ProjectID: owner, ExplorationID: task, Status: "deleted"})
	} else {
		a.broadcaster.PublishGlobal(GlobalEvent{Type: "project_deleted", ProjectID: project})
	}
	aegissJSON(w, 200, map[string]any{"deleted": max(task, project), "cleanup_failed": cleanupErr != nil})
}

// Only paused and terminal tasks reach this drain. An open task must be
// stopped separately by the operator, never by a delete request.
func (le *LiveEngine) stopForDeletion(scope db.DeletionScope) {
	if scope.WholeProject {
		le.stopProjectAudit(scope.Project)
	}
	turns := make([]*liveTurn, 0)
	le.sideMu.Lock()
	for turn, parent := range le.sideRuns {
		if slices.Contains(scope.Explorations, parent.ExplorationID) || slices.Contains(scope.Conversations, parent.ConversationID) {
			turns = append(turns, turn)
		}
	}
	le.sideMu.Unlock()
	le.convMu.Lock()
	for _, id := range scope.Conversations {
		if turn := le.convRuns[id]; turn != nil {
			turns = append(turns, turn)
		}
	}
	le.convMu.Unlock()
	le.mainMu.Lock()
	for _, id := range scope.Explorations {
		if turn := le.mainRuns[id]; turn != nil {
			turns = append(turns, turn)
		}
	}
	le.mainMu.Unlock()
	for _, turn := range turns {
		turn.cancel(agentrt.AbortUserCancel)
	}
	var active []*expRuntime
	le.mu.Lock()
	for _, id := range scope.Explorations {
		if rt := le.runtimes[id]; rt != nil {
			active = append(active, rt)
			delete(le.runtimes, id)
		}
	}
	le.mu.Unlock()
	for _, rt := range active {
		rt.cancelExec(agentrt.AbortUserCancel)
		rt.cancel()
	}
	for _, turn := range turns {
		<-turn.done
	}
	for _, rt := range active {
		rt.wg.Wait()
	}
	for _, id := range scope.Explorations {
		le.compactor.Stop(id)
	}
}

// Rename within the same parent so failed SQL commits or filesystem operations
// can restore all prior paths. Only remove the staged names after commit.
type deletionFiles struct {
	moves []stagedMove
	roots []*os.Root
}

type stagedMove struct {
	root     *os.Root
	from, to string
}

func deletionTargets(scope db.DeletionScope) []sandbox.Target {
	targets := make([]sandbox.Target, 0, len(scope.Explorations)+len(scope.Conversations))
	for _, id := range scope.Explorations {
		targets = append(targets, sandbox.Target{Scope: sandbox.ScopeTask, OwnerID: strconv.FormatInt(id, 10)})
	}
	for _, id := range scope.Conversations {
		targets = append(targets, sandbox.Target{Scope: sandbox.ScopeSession, OwnerID: fmt.Sprintf("conv-%d", id)})
	}
	return targets
}

// Called only after the locked task status checks have passed.
func removeSandboxes(ctx context.Context, sb *sandbox.Manager, scope db.DeletionScope) error {
	if !sb.Enabled() {
		return nil
	}
	for _, target := range deletionTargets(scope) {
		if err := sb.Remove(ctx, target); err != nil {
			return err
		}
	}
	return nil
}

func (f *deletionFiles) stage(data, sandboxDir string, scope db.DeletionScope) error {
	paths := map[string][]string{}
	if scope.WholeProject {
		paths[data] = append(paths[data], fmt.Sprintf("projects/%d", scope.Project))
		paths[data] = append(paths[data], fmt.Sprintf("domain-library/%d", scope.Project), fmt.Sprintf("signer-library/%d", scope.Project), fmt.Sprintf("domain-git/%d.git", scope.Project))
	}
	tasks := map[string]bool{}
	chats := map[string]bool{}
	for _, target := range deletionTargets(scope) {
		if target.Scope == sandbox.ScopeTask {
			tasks["exp"+target.OwnerID] = true
			paths[data] = append(paths[data], "explorations/"+target.OwnerID)
		} else {
			chats[target.OwnerID] = true
		}
		rel := sandbox.Config{}.LocalRootFor(target)
		paths[data] = append(paths[data], rel)
		if sandboxDir != "" && sandboxDir != data {
			paths[sandboxDir] = append(paths[sandboxDir], rel)
		}
	}
	delete(paths, "")
	for base, names := range paths {
		root, err := os.OpenRoot(base)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		f.roots = append(f.roots, root)
		if base == data {
			for _, dir := range []string{"transcripts", "noa"} {
				if err := f.match(root, dir, func(entry string) bool {
					prefix, _, hasDash := strings.Cut(entry, "-")
					return (hasDash && tasks[prefix]) || chats[strings.TrimSuffix(entry, ".jsonl")]
				}); err != nil {
					return err
				}
			}
			if scope.WholeProject {
				prefix := fmt.Sprintf("%d-", scope.Project)
				if err := f.match(root, ".aegiss-retention", func(entry string) bool { return strings.HasPrefix(entry, prefix) }); err != nil {
					return err
				}
			}
		}
		for _, name := range names {
			if err := f.move(root, name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *deletionFiles) match(root *os.Root, dir string, match func(string) bool) error {
	st, err := root.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("invalid data directory %s", dir)
	}
	d, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if match(entry.Name()) {
			if err := f.move(root, filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *deletionFiles) move(root *os.Root, path string) error {
	parent := filepath.Dir(path)
	st, err := root.Lstat(parent)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("invalid data directory %s", parent)
	}
	to := filepath.Join(parent, ".deleting-"+rand.Text())
	if err := root.Rename(path, to); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	f.moves = append(f.moves, stagedMove{root, path, to})
	return nil
}

func (f *deletionFiles) finish(commit bool) error {
	var result error
	for _, m := range f.moves {
		var err error
		if commit {
			err = m.root.RemoveAll(m.to)
		} else {
			err = m.root.Rename(m.to, m.from)
		}
		result = errors.Join(result, err)
	}
	for _, root := range f.roots {
		root.Close()
	}
	return result
}

// CleanRetiredProjects uses the same workspace boundaries as manual deletion.
func CleanRetiredProjects(ctx context.Context, engine execution.Engine) error {
	return engine.Store.DrainRetiredProjects(ctx, func(scope db.DeletionScope) error {
		if err := removeSandboxes(ctx, engine.Sandbox, scope); err != nil {
			return err
		}
		var files deletionFiles
		err := files.stage(engine.DataDir, engine.Sandbox.Config().DataDir, scope)
		return errors.Join(err, files.finish(err == nil))
	})
}
