package runtimeapi

import (
	"net/http"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/experiment"
)

func (a *aegissAPI) registerExperiments(mux *http.ServeMux) {
	const project = "/api/v1/projects/{project}"
	const group = project + "/experiments/{experiment}"
	mux.HandleFunc("GET "+project+"/experiment-datasets", a.auth(a.experimentDatasets))
	mux.HandleFunc("GET "+project+"/experiment-datasets/{dataset}/development", a.auth(a.experimentDevelopment))
	mux.HandleFunc("GET "+project+"/experiments", a.auth(a.experiments))
	mux.HandleFunc("GET "+group, a.auth(a.experimentDetail))
	mux.HandleFunc("GET "+group+"/trials", a.auth(a.experimentTrials))
	mux.HandleFunc("GET "+group+"/trials/{trial}", a.auth(a.experimentTrial))
}

func (a *aegissAPI) experimentDatasets(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	rows, err := a.store.ListExperimentDatasets(r.Context(), project, after, aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, rows, func(row db.ExperimentDataset) int64 { return row.ID })
}

func (a *aegissAPI) experimentDevelopment(w http.ResponseWriter, r *http.Request) {
	project, dataset, ok := aegissPair(w, r, "dataset")
	if !ok {
		return
	}
	body, err := a.store.DevelopmentSnapshot(r.Context(), project, dataset)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func (a *aegissAPI) experiments(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	rows, err := a.store.ListExperiments(r.Context(), project, after, aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, rows, func(row db.Experiment) int64 { return row.ID })
}

func (a *aegissAPI) experimentDetail(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "experiment")
	if !ok {
		return
	}
	row, err := a.store.GetExperiment(r.Context(), project, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, http.StatusOK, row.Revision, row)
}

func (a *aegissAPI) experimentTrials(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "experiment")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	rows, err := a.store.ListExperimentTrials(r.Context(), project, id, after, aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, rows, func(row db.ExperimentTrial) int64 { return row.ID })
}

func (a *aegissAPI) experimentTrial(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "experiment")
	if !ok {
		return
	}
	trial, ok := aegissID(w, r, "trial")
	if !ok {
		return
	}
	row, err := a.store.GetExperimentTrial(r.Context(), project, id, trial)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	group, err := a.store.GetExperiment(r.Context(), project, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, struct {
		db.ExperimentTrial
		Template          string              `json:"template"`
		Verifier          string              `json:"verifier"`
		Protocol          experiment.Protocol `json:"protocol"`
		DevelopmentSHA256 string              `json:"development_sha256"`
		HoldoutSHA256     string              `json:"holdout_sha256"`
	}{row, group.Template, group.Verifier, group.Protocol, group.DevelopmentSHA256, group.HoldoutSHA256})
}
