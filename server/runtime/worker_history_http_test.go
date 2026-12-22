package runtimeapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestWorkerHistoryHTTPAfterRevision(t *testing.T) {
	ctx, store := openRuntimeTestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(store.SetInitialPassword(ctx, []byte("fixture")))
	project, err := store.CreateProject(ctx, "history", "history")
	must(err)
	exp, err := store.CreateExploration(ctx, project.ID, nil, "", "January", 1, 0)
	must(err)
	g := store.ExplorationGraph(exp.ID)
	_, err = g.AddNode(ctx, "intent", map[string]any{"summary": "write January"}, 0, "open", "planner")
	must(err)
	n, err := g.ClaimNextIntent(ctx, "work#1")
	must(err)
	if n == nil {
		t.Fatal("missing claim")
	}
	attempt := db.WithExecution(ctx, n.Revision, n.AttemptID)
	intent := n.ID
	must(g.AppendActivity(attempt, &db.Activity{NodeID: &intent, Worker: n.Owner, Kind: "result", Summary: "January delivered", Detail: "January warehouse count is 42"}))
	must(g.SetIntentState(attempt, n.ID, []string{"running"}, "done", ""))
	next := "February inventory"
	_, err = store.ReviseExploration(ctx, exp.ID, db.ExplorationEdit{Expected: exp.Revision, Goal: &next})
	must(err)

	api := &aegissAPI{store: store, dataDir: t.TempDir()}
	call := func(query string, status int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/?"+query, nil)
		req.SetPathValue("id", fmt.Sprint(exp.ID))
		rec := httptest.NewRecorder()
		api.listWorkerHistory(rec, req)
		if rec.Code != status {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	body := call("q=January+warehouse", 200)
	var page struct {
		Items   []db.WorkerHistoryItem `json:"items"`
		HasMore bool                   `json:"has_more"`
	}
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatal(err)
	}
	if page.HasMore || len(page.Items) != 1 || page.Items[0].IntentID != n.ID || page.Items[0].Output != "January warehouse count is 42" || page.Items[0].Current {
		t.Fatalf("history page=%s", body)
	}
	if !strings.Contains(call("scope=current", 200), `"items":[]`) {
		t.Fatal("current scope should hide archived workers")
	}
	call("scope=unknown", 400)
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	req.SetPathValue("id", "999999")
	rec := httptest.NewRecorder()
	api.listWorkerHistory(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing exploration status=%d body=%s", rec.Code, rec.Body.String())
	}
}
