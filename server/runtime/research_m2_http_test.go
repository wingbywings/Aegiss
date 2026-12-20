package runtimeapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestM2HTTPResearchAndIsolation(t *testing.T) {
	ctx, store := openRuntimeTestStore(t)
	if err := store.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, "m2-http", "m2-http")
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.CreateProject(ctx, "other", "other")
	if err != nil {
		t.Fatal(err)
	}
	api := &aegissAPI{store: store, dataDir: t.TempDir()}
	body, _ := json.Marshal(map[string]any{
		"title": "http series",
		"scope": map[string]any{
			"products": []map[string]string{{"id": "p1", "name": "One"}},
			"metrics":  []map[string]string{{"id": "price", "name": "Price"}},
		},
		"auto_start": false,
	})
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "create-1")
	req.SetPathValue("project", itoa(project.ID))
	rec := httptest.NewRecorder()
	api.createResearch(rec, req)
	if rec.Code != 201 {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Series db.ResearchSeries `json:"series"`
		Task   db.Exploration    `json:"task"`
	}
	if err = json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.SetPathValue("project", itoa(other.ID))
	req.SetPathValue("series", itoa(created.Series.ID))
	rec = httptest.NewRecorder()
	api.getResearch(rec, req)
	if rec.Code == 200 {
		t.Fatal("cross-domain research read succeeded")
	}
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.SetPathValue("project", itoa(other.ID))
	req.SetPathValue("version", "1")
	rec = httptest.NewRecorder()
	api.downloadResearchData(rec, req)
	if rec.Code == 200 {
		t.Fatal("cross-domain snapshot download succeeded")
	}
	req = httptest.NewRequest(http.MethodGet, "/?from=1&to=1", nil)
	req.SetPathValue("project", itoa(other.ID))
	rec = httptest.NewRecorder()
	api.diffResearch(rec, req)
	if rec.Code == 200 {
		t.Fatal("cross-domain diff succeeded")
	}
	req = httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{"version_id":1}`)))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("project", itoa(other.ID))
	rec = httptest.NewRecorder()
	api.previewContinueResearch(rec, req)
	if rec.Code == 200 {
		t.Fatal("cross-domain continue preview succeeded")
	}
	req = httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{"version_id":1}`)))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("project", itoa(project.ID))
	req.SetPathValue("series", itoa(created.Series.ID))
	rec = httptest.NewRecorder()
	api.confirmResearchBaseline(rec, req)
	if rec.Code == 200 {
		t.Fatal("model or unauthenticated confirm path accepted an unfinished version")
	}
}

func itoa(v int64) string {
	return jsonNumber(v)
}

func jsonNumber(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
