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
