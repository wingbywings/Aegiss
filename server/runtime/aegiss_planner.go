package runtimeapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func (a *aegissAPI) models(w http.ResponseWriter, r *http.Request) {
	names := []string{}
	excluded := []string{}
	priced := []string{}
	models := a.engine.ResolveAllPlanningModels(r.Context())
	for _, m := range models {
		names = append(names, m.Name)
		if m.Excluded {
			excluded = append(excluded, m.Name)
		}
		if m.Price.Priced {
			priced = append(priced, m.Name)
		}
	}
	_, defaultModel, configured := a.engine.DefaultPlannerProvider(r.Context())
	aegissJSON(w, http.StatusOK, map[string]any{"models": names, "excluded": excluded, "priced": priced, "configured": configured, "model": defaultModel})
}

func (a *aegissAPI) previewPlan(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if _, err := a.store.GetProject(r.Context(), project); err != nil {
		aegissStoreError(w, err)
		return
	}
	var def taskplan.Definition
	if !aegissDecode(w, r, &def) {
		return
	}
	def.Goal = strings.TrimSpace(def.Goal)
	if def.Goal == "" {
		aegissError(w, http.StatusUnprocessableEntity, "goal_required")
		return
	}
	for _, raw := range def.Inputs {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			aegissError(w, http.StatusUnprocessableEntity, "invalid_input_versions")
			return
		}
		if _, _, err := a.store.GetProjectUpload(r.Context(), project, id); err != nil {
			aegissStoreError(w, err)
			return
		}
	}
	if !a.validateTaskContext(w, r, project, def) {
		return
	}
	steps, err := a.engine.PlanProject(r.Context(), project, def)
	if err != nil {
		aegissJSON(w, http.StatusUnprocessableEntity, map[string]string{"code": "plan_unavailable", "message": err.Error()})
		return
	}
	aegissJSON(w, http.StatusOK, steps)
}
