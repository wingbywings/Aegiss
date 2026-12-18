package runtimeapi

import (
	"context"
	"net/http"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/evolution"
)

func (a *aegissAPI) registerPlannerProfiles(mux *http.ServeMux) {
	const root = "/api/v1/projects/{project}/planner-profiles"
	mux.HandleFunc("GET "+root, a.auth(a.plannerProfiles))
	mux.HandleFunc("POST "+root, a.auth(a.plannerProfiles))
	mux.HandleFunc("GET "+root+"/rollout", a.auth(a.plannerRollout))
	mux.HandleFunc("POST "+root+"/rollout", a.auth(a.plannerRollout))
	mux.HandleFunc("GET "+root+"/{profile}/checks", a.auth(a.plannerProfileChecks))
	mux.HandleFunc("POST "+root+"/{profile}/checks", a.auth(a.plannerProfileChecks))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/planner-profile", a.auth(a.runPlannerProfile))
}

func (a *aegissAPI) plannerProfiles(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		after, ok := aegissCursor(w, r)
		if !ok {
			return
		}
		list, err := a.store.PlannerProfiles(r.Context(), project, after, aegissPageSize+1)
		if err != nil {
			evolutionError(w, err)
			return
		}
		clean, err := a.store.ProjectTextRedactor(r.Context(), a.vault, project)
		if err != nil {
			evolutionError(w, err)
			return
		}
		for i := range list {
			list[i].Label = clean(list[i].Label)
			list[i].Guidance = clean(list[i].Guidance)
		}
		aegissPage(w, list, func(p db.PlannerProfile) int64 { return p.ID })
		return
	}
	var def evolution.PlannerProfile
	key, ok := aegissRequestKey(w, r)
	if !ok || !aegissDecodeLimit(w, r, &def, 16<<10) {
		return
	}
	clean, err := a.store.ProjectTextRedactor(r.Context(), a.vault, project)
	if err != nil {
		evolutionError(w, err)
		return
	}
	def.Label, def.Guidance = clean(def.Label), clean(def.Guidance)
	if err = def.Validate(); err == nil {
		err = a.engine.ValidatePlannerProfile(def)
	}
	if err != nil {
		evolutionError(w, err)
		return
	}
	profile, err := a.store.CreatePlannerProfile(r.Context(), project, key, def)
	if err != nil {
		evolutionError(w, err)
		return
	}
	aegissJSON(w, http.StatusCreated, profile)
}

func (a *aegissAPI) plannerRollout(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		state, err := a.store.PlannerStatus(r.Context(), project)
		if err != nil {
			evolutionError(w, err)
			return
		}
		aegissResource(w, http.StatusOK, state.Epoch, state)
		return
	}
	epoch, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	key, ok := aegissRequestKey(w, r)
	var decision db.PlannerDecision
	if !ok || !aegissDecode(w, r, &decision) {
		return
	}
	next, err := a.store.DecidePlannerProfile(r.Context(), project, epoch, key, a.engine.PlannerProfileBinding(), decision)
	if err != nil {
		evolutionError(w, err)
		return
	}
	aegissResource(w, http.StatusOK, next.Epoch, next)
}

func (a *aegissAPI) plannerProfileChecks(w http.ResponseWriter, r *http.Request) {
	project, profile, ok := aegissPair(w, r, "profile")
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		after, ok := aegissCursor(w, r)
		if !ok {
			return
		}
		tests, err := a.store.PlannerChecks(r.Context(), project, profile, after, aegissPageSize+1)
		if err != nil {
			evolutionError(w, err)
			return
		}
		aegissPage(w, tests, func(t db.PlannerCheck) int64 { return t.ID })
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok || !aegissDecode(w, r, &struct{}{}) {
		return
	}
	binding := a.engine.PlannerProfileBinding()
	if binding == "" {
		aegissError(w, http.StatusServiceUnavailable, "planner_unavailable")
		return
	}
	clean, err := a.store.ProjectTextRedactor(r.Context(), a.vault, project)
	if err != nil {
		evolutionError(w, err)
		return
	}
	check, fixtures, err := a.store.BeginPlannerCheck(r.Context(), project, profile, key, binding, a.engine.PlannerCheckTimeout())
	if err != nil {
		evolutionError(w, err)
		return
	}
	if len(fixtures) > 0 {
		report := evolution.PlannerReport{Suite: binding}
		if clean(fixtures[0].Guidance) == fixtures[0].Guidance && clean(fixtures[1].Guidance) == fixtures[1].Guidance {
			bench, stop := context.WithTimeout(r.Context(), a.engine.PlannerCheckTimeout())
			report = a.engine.ComparePlannerProfiles(bench, fixtures[0].PlannerProfile, fixtures[1].PlannerProfile)
			stop()
		}
		settle, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer cancel()
		check, err = a.store.FinishPlannerCheck(settle, project, check, report)
		if err != nil {
			evolutionError(w, err)
			return
		}
	}
	aegissJSON(w, http.StatusOK, check)
}

func (a *aegissAPI) runPlannerProfile(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	p, err := a.store.RunPlannerProfile(r.Context(), project, run)
	if err != nil {
		evolutionError(w, err)
		return
	}
	clean, err := a.store.ProjectTextRedactor(r.Context(), a.vault, project)
	if err != nil {
		evolutionError(w, err)
		return
	}
	p.Definition.Label = clean(p.Definition.Label)
	p.Definition.Guidance = clean(p.Definition.Guidance)
	aegissJSON(w, http.StatusOK, p)
}
