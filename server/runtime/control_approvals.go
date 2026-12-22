package runtimeapi

import (
	"errors"
	"net/http"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func controlProblem(err error) (int, map[string]any) {
	switch {
	case errors.Is(err, db.ErrControlDenied):
		return http.StatusForbidden, map[string]any{"code": "control_denied", "message": "Run control denied by policy"}
	case errors.Is(err, db.ErrPeriodTerminal):
		return http.StatusConflict, map[string]any{"code": "research_period_terminal", "message": "Ended recurring research periods cannot be restarted in place. Trigger a new run from the recurring research plan."}
	case errors.Is(err, db.ErrPeriodExpired):
		return http.StatusConflict, map[string]any{"code": "research_period_expired", "message": "This recurring research period has passed its deadline and cannot be resumed."}
	case errors.Is(err, db.ErrPeriodSourceUnavailable):
		return http.StatusConflict, map[string]any{"code": "research_period_source_unavailable", "message": "The baseline version for this research period is unavailable or withdrawn."}
	case errors.Is(err, db.ErrPeriodWorkerLimit):
		return http.StatusConflict, map[string]any{"code": "research_period_worker_limit", "message": "Worker count exceeds the recurring research plan limit."}
	case errors.Is(err, db.ErrAegissStale):
		return http.StatusPreconditionFailed, map[string]any{"code": "revision_changed", "message": http.StatusText(http.StatusPreconditionFailed)}
	case errors.Is(err, db.ErrAegissConflict):
		return http.StatusConflict, map[string]any{"code": "conflict", "message": http.StatusText(http.StatusConflict)}
	}
	return 0, nil
}

func (a *aegissAPI) controlPolicy(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	var result db.ControlPolicy
	var err error
	if r.Method == http.MethodGet {
		result, err = a.store.GetControlPolicy(r.Context(), project)
	} else {
		revision, ok := aegissExpected(w, r)
		if !ok {
			return
		}
		var input db.ControlPolicy
		if !aegissDecode(w, r, &input) {
			return
		}
		if !input.Valid() {
			aegissError(w, http.StatusUnprocessableEntity, "invalid_control_policy")
			return
		}
		input.Revision = int64(revision)
		result, err = a.store.UpdateControlPolicy(r.Context(), project, input)
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, http.StatusOK, int(result.Revision), result)
}
