package runtimeapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/sidequestion"
)

type pauseAnswer struct {
	llm.Provider
	requests []llm.CompletionRequest
}

func (p *pauseAnswer) Complete(_ context.Context, r llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.requests = append(p.requests, r)
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("unknown")}}, "end_turn", llm.Usage{}, nil
}

func TestPauseReportHTTPAndPlannerIsolation(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetInitialPassword(ctx, []byte("fixture")))
	project, err := s.CreateProject(ctx, "review", "review")
	must(err)
	exp, err := s.CreateExploration(ctx, project.ID, nil, "", "local document", 2, 0)
	must(err)
	g := s.ExplorationGraph(exp.ID)
	id, err := g.AddNode(ctx, "intent", map[string]any{"summary": "document"}, 0, "open", "planner")
	must(err)
	attempt, err := g.ClaimNextIntent(ctx, "worker")
	must(err)
	c := db.WithExecution(ctx, exp.Revision, attempt.AttemptID)
	_, err = g.BeginReceipt(c, id, "kalshi_trade")
	must(err)
	must(g.SetIntentStateWithCause(c, id, []string{"running"}, "exhausted", "", "worker_timeout"))
	_, err = g.AppendInterruptNotice(ctx, exp.Revision, 0, false, func(_ []db.ClassifiedUncertainReceipt, _ []int64) db.Activity {
		return db.Activity{Kind: "result", Tool: "uncertain-operation-pause", Detail: "sensitive-content"}
	})
	must(err)
	api := &aegissAPI{store: s}
	mux := http.NewServeMux()
	api.registerReactRuntime(mux)
	path := fmt.Sprintf("/api/v1/explorations/%d/pause-report", exp.ID)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
	if rr.Code != 401 {
		t.Fatalf("unauthenticated %d", rr.Code)
	}
	get := func(handler http.HandlerFunc, query string, status int) string {
		t.Helper()
		r := httptest.NewRequest("GET", path+"?"+query, nil)
		r.SetPathValue("id", fmt.Sprint(exp.ID))
		r.SetPathValue("project", fmt.Sprint(project.ID))
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != status || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("HTTP %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	get(api.pauseReport, "offset=-1", 400)
	get(api.pauseReport, fmt.Sprintf("project_id=%d", project.ID+1), 404)
	get(api.pauseMetrics, "from=bad", 400)
	get(api.pauseMetrics, "", 200)
	key, err := g.ActivePauseID(ctx, exp.Revision)
	must(err)
	body := get(api.pauseReport, "", 200)
	if !strings.Contains(body, key) || strings.Contains(body, "sensitive-content") {
		t.Fatal(body)
	}
	prov := &pauseAnswer{}
	runner := agentrt.NewSideQuestionRunner(s, prov, sidequestion.Model{Name: "fixture", Model: "fixture", WindowTokens: 32000})
	parent := api.explorationSideParent(exp.ID, 0, "planner")
	for i := 0; i < 2; i++ {
		ex, err := runner.Ask(ctx, parent, fmt.Sprint("question-", i), "What happened?", nil)
		must(err)
		if ex.Context.ReportAsOf == "" || ex.Question != "What happened?" || ex.Answer != "unknown" {
			t.Fatal(ex)
		}
	}
	if len(prov.requests) != 2 {
		t.Fatalf("unexpected calls %d", len(prov.requests))
	}
	for _, r := range prov.requests {
		raw, err := json.Marshal(r.Messages)
		must(err)
		if !strings.Contains(string(raw), key) || strings.Contains(string(raw), "sensitive-content") || len(r.Tools) != 0 {
			t.Fatal("planner side request was not isolated")
		}
	}
	cur, err := s.GetExploration(ctx, exp.ID)
	must(err)
	rows, err := g.Attempts(ctx, 0)
	must(err)
	rs, err := g.Receipts(ctx, 0)
	must(err)
	if cur.Status != "paused" || len(rows) != 1 || len(rs) != 1 || rs[0].State != "unknown" {
		t.Fatal("read altered state")
	}
}
