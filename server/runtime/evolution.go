package runtimeapi

import (
	"errors"
	"net/http"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/evolution"
)

func (a *aegissAPI) registerEvolution(mux *http.ServeMux) {
	const p = "/api/v1/projects/{project}"
	const c = p + "/candidates/{candidate}"
	const b = p + "/evolution/bindings/{binding}"
	mux.HandleFunc("GET "+p+"/candidates", a.auth(a.evolutionCandidates))
	mux.HandleFunc("GET "+c, a.auth(a.evolutionCandidate))
	mux.HandleFunc("GET "+c+"/qualifications", a.auth(a.evolutionQualifications))
	mux.HandleFunc("GET "+p+"/evolution/bindings", a.auth(a.evolutionBindings))
	mux.HandleFunc("GET "+b+"/uses", a.auth(a.evolutionBindingUses))
	mux.HandleFunc("GET /api/v1/evolution/library", a.auth(a.evolutionLibrary))
}

func evolutionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, evolution.ErrInvalid):
		aegissError(w, http.StatusBadRequest, "invalid_candidate")
	default:
		aegissStoreError(w, err)
	}
}

func (a *aegissAPI) redactEvolution(r *http.Request, project int64, entries ...*evolution.Draft) error {
	sanitize, err := a.store.ProjectTextRedactor(r.Context(), a.vault, project)
	if err != nil {
		return err
	}
	for _, item := range entries {
		item.Title, item.Statement = sanitize(item.Title), sanitize(item.Statement)
	}
	return nil
}

func (a *aegissAPI) evolutionCandidates(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	items, err := a.store.ListEvolutionCandidates(r.Context(), project, after, aegissPageSize+1)
	if err != nil {
		evolutionError(w, err)
		return
	}
	drafts := make([]*evolution.Draft, len(items))
	for i := range items {
		drafts[i] = &items[i].Draft
	}
	if err = a.redactEvolution(r, project, drafts...); err != nil {
		evolutionError(w, err)
		return
	}
	aegissPage(w, items, func(item db.EvolutionCandidate) int64 { return item.ID })
}

func (a *aegissAPI) evolutionCandidate(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "candidate")
	if !ok {
		return
	}
	item, err := a.store.GetEvolutionCandidate(r.Context(), project, id)
	if err != nil {
		evolutionError(w, err)
		return
	}
	if err = a.redactEvolution(r, project, &item.Draft); err != nil {
		evolutionError(w, err)
		return
	}
	aegissResource(w, http.StatusOK, item.Revision, item)
}

func (a *aegissAPI) evolutionQualifications(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "candidate")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	items, err := a.store.EvolutionChecks(r.Context(), project, id, after, aegissPageSize+1)
	if err != nil {
		evolutionError(w, err)
		return
	}
	aegissPage(w, items, func(item db.EvolutionCheck) int64 { return item.ID })
}

func (a *aegissAPI) evolutionBindings(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	rows, err := a.store.EvolutionBindings(r.Context(), project, after, aegissPageSize+1)
	if err != nil {
		evolutionError(w, err)
		return
	}
	aegissPage(w, rows, func(item db.EvolutionBinding) int64 { return item.ID })
}

func (a *aegissAPI) evolutionBindingUses(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "binding")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	rows, err := a.store.EvolutionBindingImpact(r.Context(), project, id, after, aegissPageSize+1)
	if err != nil {
		evolutionError(w, err)
		return
	}
	aegissPage(w, rows, func(item db.ProjectRun) int64 { return item.ID })
}

func (a *aegissAPI) evolutionLibrary(w http.ResponseWriter, r *http.Request) {
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	rows, err := a.store.EvolutionPublications(r.Context(), after, aegissPageSize+1)
	if err != nil {
		evolutionError(w, err)
		return
	}
	aegissPage(w, rows, func(item db.EvolutionPublication) int64 { return item.ID })
}
