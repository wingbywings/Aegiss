package runtimeapi

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/sandbox"
)

func (a *aegissAPI) registerAutomation(mux *http.ServeMux) {
	const root = workbenchRoot + "/{key}/"
	mux.HandleFunc("GET "+root+"automation", a.auth(a.taskAutomation))
	mux.HandleFunc("GET "+root+"diff", a.auth(a.taskDiff))
	mux.HandleFunc("POST "+root+"triggers", a.auth(a.withWorkspace(a.taskAutomation)))
	mux.HandleFunc("POST "+root+"triggers/{trigger}/{action}", a.auth(a.withWorkspace(a.taskAutomation)))
	mux.HandleFunc("POST /api/v1/projects/{project}/research-inbox/{notice}/read", a.auth(a.readResearchNotice))
}

func (a *aegissAPI) readResearchNotice(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	id, ok := aegissID(w, r, "notice")
	if !ok {
		return
	}
	a.planResponse(w, map[string]bool{"read": true}, a.store.ReadResearchNotice(r.Context(), project, id))
}

func (a *aegissAPI) planResponse(w http.ResponseWriter, v any, err error) {
	switch {
	case err == nil:
		aegissJSON(w, 200, v)
	case errors.Is(err, sql.ErrNoRows):
		aegissError(w, 404, "not_found")
	case errors.Is(err, db.ErrArtifactKind), errors.Is(err, db.ErrDependencyUnavailable), errors.Is(err, db.ErrDependencyInvalid), errors.Is(err, db.ErrDependencyImport):
		taskFileError(w, err)
	case errors.Is(err, db.ErrResearchWithdrawn):
		aegissError(w, http.StatusConflict, "source_withdrawn")
	case errors.Is(err, db.ErrResearchConflict):
		aegissError(w, http.StatusConflict, "baseline_conflict")
	case errors.Is(err, db.ErrResearch):
		aegissError(w, http.StatusUnprocessableEntity, "invalid_research")
	case errors.Is(err, db.ErrKnowledge):
		aegissError(w, http.StatusUnprocessableEntity, "invalid_research")
	default:
		aegissStoreError(w, err)
	}
}

func (a *aegissAPI) taskDiff(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	diff, err := a.store.ExecutionDiffBySpec(r.Context(), project, r.PathValue("key"), r.URL.Query().Get("from"), r.URL.Query().Get("to"))
	a.planResponse(w, map[string]string{"diff": diff}, err)
}

func (a *aegissAPI) taskAutomation(w http.ResponseWriter, r *http.Request) {
	p, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	key := r.PathValue("key")
	root, err := strconv.ParseInt(strings.TrimPrefix(key, "react:"), 10, 64)
	if err != nil || root <= 0 || key != "react:"+strconv.FormatInt(root, 10) {
		aegissError(w, 404, "not_found")
		return
	}
	if _, err = a.store.WorkbenchTask(ctx, p, key); workbenchError(w, err) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "GET" {
		details, err := a.store.TaskAutomation(ctx, p, root)
		a.planResponse(w, details, err)
		return
	}
	now := time.Now()
	if r.PathValue("trigger") == "" {
		var cfg db.TriggerConfig
		if !aegissDecode(w, r, &cfg) {
			return
		}
		if cfg.Acceptance != nil && validateAcceptance(*cfg.Acceptance) != nil {
			aegissError(w, 422, "invalid_acceptance")
			return
		}
		trigger, err := a.store.SaveTaskTrigger(ctx, p, root, cfg, now)
		a.planResponse(w, trigger, err)
		return
	}
	id, ok := aegissID(w, r, "trigger")
	if !ok || workbenchError(w, a.store.OwnsTaskTrigger(ctx, p, root, id)) {
		return
	}
	var req struct {
		Revision          int64  `json:"revision"`
		Key               string `json:"key"`
		ExtraInstructions string `json:"extra_instructions"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Revision < 1 {
		aegissError(w, 422, "missing_revision")
		return
	}
	switch action := r.PathValue("action"); action {
	case "pause", "resume":
		trigger, err := a.store.SwitchTaskTrigger(ctx, p, id, req.Revision, action == "resume", now)
		a.planResponse(w, trigger, err)
	case "test":
		if strings.TrimSpace(req.Key) == "" || len(req.Key) > 128 {
			aegissError(w, 422, "invalid_idempotency_key")
			return
		}
		fire, err := a.live.dispatchOrdinaryWithNote(ctx, p, id, req.Revision, req.Key, req.ExtraInstructions, now)
		if err == nil {
			a.live.launchOrdinary(a.appCtx, fire)
		}
		a.planResponse(w, fire, err)
	default:
		aegissError(w, 404, "unknown_action")
	}
}

func (le *LiveEngine) meterPeriod(ctx context.Context, rt *expRuntime, id int64, final bool) context.Context {
	if rt.periodLimit == nil {
		return ctx
	}
	return execution.WithResearchMeter(ctx, le.store, id, final, func(err error) {
		if errors.Is(err, db.ErrPeriodLimit) {
			select {
			case rt.periodLimit <- struct{}{}:
			default:
			}
		} else if errors.Is(err, db.ErrMissingPrice) || errors.Is(err, db.ErrResearchWithdrawn) {
			rt.cancelExec(agentrt.AbortPeriodPause)
			rt.cancel()
			le.bc.PublishStatus(expStreamKey(id), StreamStatus{Status: "paused"})
			le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: id, Status: "paused"})
		}
	})
}

func (le *LiveEngine) dispatchOrdinary(ctx context.Context, p, id, rev int64, key string, now time.Time) (db.ResearchFire, error) {
	return le.dispatchOrdinaryWithNote(ctx, p, id, rev, key, "", now)
}

func (le *LiveEngine) dispatchOrdinaryWithNote(ctx context.Context, p, id, rev int64, key, note string, now time.Time) (db.ResearchFire, error) {
	engine := le.engine.Load()
	sb := engine.Sandbox
	if sb == nil {
		sb = sandbox.Default()
	}
	b := prepareTaskInputs(ctx, nil, func(task int64) string { return taskWorkspaceRoot(engine.DataDir, sb, task) })
	fire, err := le.store.DispatchTaskTriggerWithNote(ctx, p, id, rev, key, note, now, &b.TaskFileBatch)
	b.finish(err == nil && !fire.Replay && fire.Task > 0)
	return fire, err
}

func (le *LiveEngine) launchOrdinary(ctx context.Context, fire db.ResearchFire) {
	if fire.Replay || fire.Task == 0 || fire.State != "started" {
		return
	}
	if fire.InPlace {
		_ = le.waitCancelledRuntime(ctx, fire.Task, true)
	}
	exp, err := le.store.GetExploration(ctx, fire.Task)
	if err != nil || exp == nil || exp.Status != "open" {
		return
	}
	le.Start(ctx, exp)
	le.bc.PublishStatus(expStreamKey(exp.ID), StreamStatus{Status: exp.Status})
	le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ProjectID: exp.ProjectID, ExplorationID: exp.ID, Status: exp.Status})
}

// RunResearchSchedules drives unified task schedules and continuous auto-follow-up triggers.
// Slot and event deduplication are persisted independently of this loop and its clock.
func (le *LiveEngine) RunResearchSchedules(ctx context.Context) {
	if le == nil || le.store == nil {
		return
	}
	timer := time.NewTicker(15 * time.Second)
	defer timer.Stop()
	for ctx.Err() == nil {
		le.runOrdinarySchedules(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-le.scheduleWake:
		}
	}
}

// Run within the existing schedule owner. Never create a second live engine.
func (le *LiveEngine) runOrdinarySchedules(ctx context.Context, now time.Time) {
	due, err := le.store.DueTaskTriggers(ctx, now)
	if err != nil && ctx.Err() == nil {
		log.Printf("[tasks] list scheduled triggers: %v", err)
	}
	for _, pair := range due {
		if ctx.Err() != nil {
			return
		}
		le.lifecycle.RLock()
		fire, err := le.dispatchOrdinary(ctx, pair[0], pair[1], 0, "", now)
		if err == nil {
			le.launchOrdinary(ctx, fire)
		} else if ctx.Err() == nil {
			log.Printf("[tasks] trigger %d: %v", pair[1], err)
		}
		le.lifecycle.RUnlock()
	}
}
