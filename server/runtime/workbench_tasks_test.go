package runtimeapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestWorkbenchHTTPCompatibility(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "tasks", "tasks")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateProject(ctx, "other", "other")
	if err != nil {
		t.Fatal(err)
	}
	api := &aegissAPI{store: s, dataDir: t.TempDir(), broadcaster: NewBroadcaster()}
	create := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/", bytes.NewBufferString(body))
		req.SetPathValue("project", itoa(p.ID))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.createExploration(w, req)
		return w
	}
	if w := create(`{"project_id":` + itoa(other.ID) + `,"goal":"foreign","auto_start":false}`); w.Code != 400 {
		t.Fatal(w.Code)
	}
	w := create(`{"goal":"one run","restricted_writes":true,"auto_start":false}`)
	if w.Code != 201 {
		t.Fatal(w.Body.String())
	}
	var e db.Exploration
	if err = json.Unmarshal(w.Body.Bytes(), &e); err != nil || !e.RestrictedWrites || e.Status != "paused" {
		t.Fatal(e, err)
	}
	_, _, _, err = s.CreateResearch(ctx, db.ResearchStart{ProjectID: p.ID, Title: "series", Scope: db.ResearchScope{Objective: "changes", AdvancementMode: db.ResearchAdvanceManual}, Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	key := "react:" + itoa(e.ID)
	read := func(project int64, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.SetPathValue("project", itoa(project))
		req.SetPathValue("key", key)
		out := httptest.NewRecorder()
		api.workbenchRead(out, req, path)
		return out
	}
	var list struct {
		Tasks []db.WorkbenchTask `json:"tasks"`
	}
	w = read(p.ID, "")
	if err = json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Tasks) != 2 {
		t.Fatal(w.Body.String(), err)
	}
	for _, path := range []string{"/{key}", "/{key}/executions", "/{key}/triggers"} {
		if w = read(p.ID, path); w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		if w = read(other.ID, path); w.Code != 404 {
			t.Fatal(w.Body.String())
		}
	}
	old, err := s.ListExplorations(ctx, p.ID)
	if err != nil || len(old) != 2 {
		t.Fatal(err, old)
	}
}
