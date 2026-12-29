package runtimeapi

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/sandbox"
)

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
			rt.cancelExec(agentrt.AbortUserPause)
			rt.cancel()
			le.bc.PublishStatus(expStreamKey(id), StreamStatus{Status: "paused"})
			le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: id, Status: "paused"})
		}
	})
}

func (le *LiveEngine) launchResearch(ctx context.Context, id int64) {
	if id == 0 {
		return
	}
	exp, err := le.store.GetExploration(ctx, id)
	if err != nil || exp == nil || exp.Status != "open" {
		return
	}
	if le.startRuntime(ctx, exp, startOptions{trigger: agentrt.TriggerEvent{Kind: "start", Detail: "Research period started"}, wakeNow: true}) {
		le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ProjectID: exp.ProjectID, ExplorationID: id, Status: "open"})
	}
}

// Trials and scheduled slots use the same workspace as their runtime.
func (le *LiveEngine) dispatchResearch(ctx context.Context, project, id, revision int64, key string, now time.Time) (db.ResearchFire, error) {
	engine := le.engine.Load()
	sb := engine.Sandbox
	if sb == nil {
		sb = sandbox.Default()
	}
	b := prepareTaskInputs(ctx, nil, func(task int64) string { return taskWorkspaceRoot(engine.DataDir, sb, task) })
	fire, err := le.store.DispatchResearchWithInputs(ctx, project, id, revision, key, now, &b.TaskFileBatch)
	b.finish(err == nil && fire.Task != 0)
	return fire, err
}

// Runs only in the server process that owns LiveEngine. Slot and event
// deduplication are persisted independently of this loop and of its clock.
func (le *LiveEngine) RunResearchSchedules(ctx context.Context) {
	if le == nil || le.store == nil {
		return
	}
	timer := time.NewTicker(15 * time.Second)
	defer timer.Stop()
	for ctx.Err() == nil {
		now := time.Now()
		plans, err := le.store.DueResearchPlans(ctx, now)
		if err != nil && ctx.Err() == nil {
			log.Printf("[research] list plans: %v", err)
		}
		for _, pair := range plans {
			if ctx.Err() != nil {
				return
			}
			le.lifecycle.RLock()
			fire, err := le.dispatchResearch(ctx, pair[0], pair[1], 0, "", now)
			if err == nil {
				le.launchResearch(ctx, fire.Task)
			} else if ctx.Err() == nil {
				log.Printf("[research] plan %d: %v", pair[1], err)
			}
			le.lifecycle.RUnlock()
		}
		le.runOrdinarySchedules(ctx, now)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (a *aegissAPI) registerResearchPlans(mux *http.ServeMux) {
	const root = "/api/v1/projects/{project}/research-plans"
	mux.HandleFunc("GET "+root, a.auth(a.researchPlans))
	mux.HandleFunc("POST "+root, a.auth(a.researchPlans))
	mux.HandleFunc("POST "+root+"/{plan}/{action}", a.auth(a.planAction))
	mux.HandleFunc("POST /api/v1/projects/{project}/research-inbox/{notice}/read", a.auth(a.readResearchNotice))
}
func (a *aegissAPI) planResponse(w http.ResponseWriter, v any, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		aegissError(w, 404, "not_found")
		return
	}
	if err != nil {
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, v)
}
func (a *aegissAPI) researchPlans(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if r.Method == "GET" {
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		data, err := a.store.ResearchDashboard(r.Context(), project, before)
		a.planResponse(w, data, err)
		return
	}
	var p db.ResearchPlan
	if !aegissDecode(w, r, &p) {
		return
	}
	p.Project = project
	saved, err := a.store.SaveResearchPlan(r.Context(), p, time.Now())
	a.planResponse(w, saved, err)
}
func (a *aegissAPI) planAction(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	id, ok := aegissID(w, r, "plan")
	if !ok {
		return
	}
	var req struct {
		Revision int64 `json:"revision"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	switch action := r.PathValue("action"); action {
	case "enable", "pause":
		p, err := a.store.SwitchResearchPlan(r.Context(), project, id, req.Revision, action == "enable", time.Now())
		a.planResponse(w, p, err)
	case "trial":
		key := r.Header.Get("Idempotency-Key")
		if key == "" {
			aegissError(w, 422, "idempotency_key_required")
			return
		}
		if a.live == nil {
			aegissError(w, 503, "unavailable")
			return
		}
		a.live.lifecycle.RLock()
		defer a.live.lifecycle.RUnlock()
		f, err := a.live.dispatchResearch(r.Context(), project, id, req.Revision, key, time.Now())
		if err == nil {
			a.live.launchResearch(a.appCtx, f.Task)
		}
		a.planResponse(w, f, err)
	default:
		aegissError(w, 404, "not_found")
	}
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
