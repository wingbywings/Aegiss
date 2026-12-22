package runtimeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/objective"
)

func m3RuntimeFixture(t *testing.T) (context.Context, *db.AegissStore, db.ResearchPlan) {
	ctx, s := openRuntimeTestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetInitialPassword(ctx, []byte("test")))
	project, err := s.CreateProject(ctx, "plans", "plans")
	must(err)
	series, _, e, err := s.CreateResearch(ctx, db.ResearchStart{ProjectID: project.ID, Title: "weekly", Scope: db.ResearchScope{Products: []db.ResearchProductRef{{ID: "p1", Name: "one"}}, Metrics: []db.ResearchMetricRef{{ID: "price", Name: "price"}}}})
	must(err)
	raw := []byte(`{"schema_version":1,"template":"competitor_tracking_v1","collected_at":"2026-02-02T00:00:00Z","products":[{"id":"p1","name":"one","metrics":[{"id":"price","name":"price","status":"not_applicable","reason":"not offered","source":{"id":"site","collected_at":"2026-02-02T00:00:00Z"}}]}]}`)
	v, val, err := s.SubmitResearch(ctx, project.ID, e.ID, raw)
	must(err)
	if !val.OK {
		t.Fatal(val)
	}
	achieveRuntimeExploration(t, ctx, s, e.ID)
	_, err = s.AcceptResearchVersion(ctx, project.ID, v.ID)
	must(err)
	_, err = s.ConfirmResearchBaseline(ctx, project.ID, series.ID, v.ID, nil, "operator", "")
	must(err)
	draft := db.ResearchPlan{Project: project.ID, Series: series.ID, Config: db.ResearchPlanConfig{Template: db.ResearchTemplateV1, Baseline: "fixed", Version: v.ID, Approval: "manual",
		Schedule: objective.Schedule{Timezone: "Asia/Shanghai", At: "09:00", Weekdays: []int{1}, WindowMinutes: 30, Misfire: "latest"},
		Limits:   db.ResearchLimits{Calls: 20, Tokens: 200000, Concurrent: 2, Workers: 1, Minutes: 60}}}
	return ctx, s, draft
}

func TestM3HTTPAndCrashRecovery(t *testing.T) {
	ctx, s, draft := m3RuntimeFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	engine := execution.Engine{Store: s, DataDir: t.TempDir()}
	live := NewLiveEngine(s, engine, nil)
	defer live.Shutdown()
	api := &aegissAPI{store: s, live: live, appCtx: context.Background()}
	call := func(h http.HandlerFunc, pid, id int64, action string, body any, status int) []byte {
		t.Helper()
		b, err := json.Marshal(body)
		must(err)
		req := httptest.NewRequest("POST", "/", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("project", itoa(pid))
		req.SetPathValue("plan", itoa(id))
		req.SetPathValue("action", action)
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != status {
			t.Fatalf("got %d %s", rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}
	var p db.ResearchPlan
	must(json.Unmarshal(call(api.researchPlans, draft.Project, 0, "", draft, 200), &p))
	if p.Enabled || len(p.Preview) != 3 {
		t.Fatal(p)
	}
	body := map[string]int64{"revision": p.Revision}
	call(api.planAction, draft.Project+1, p.ID, "enable", body, 404)
	call(api.planAction, draft.Project, p.ID, "trial", body, 422)
	must(json.Unmarshal(call(api.planAction, draft.Project, p.ID, "enable", body, 200), &p))
	call(api.planAction, draft.Project, p.ID, "pause", body, 409)
	// Simulate the process exiting immediately after dispatch committed.
	fire, err := s.DispatchResearch(ctx, draft.Project, p.ID, p.Revision, "once", time.Now())
	must(err)
	if fire.Task == 0 {
		t.Fatal(fire)
	}
	if live.RecoverOpen(ctx) != 1 || live.RecoverOpen(ctx) != 0 {
		t.Fatal("non-idempotent recovery")
	}
	again, err := s.DispatchResearch(ctx, draft.Project, p.ID, p.Revision, "once", time.Now())
	must(err)
	if again.Task != fire.Task {
		t.Fatal(again)
	}
}

func TestM3MeteredPool(t *testing.T) {
	ctx, s, draft := m3RuntimeFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	draft.Config.Limits.Calls = 5
	plan, err := s.SaveResearchPlan(ctx, draft, time.Now())
	must(err)
	fire, err := s.DispatchResearch(ctx, draft.Project, plan.ID, plan.Revision, "charge-test", time.Now())
	must(err)
	var primary, backup atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primary.Add(1)
		w.WriteHeader(402)
		_, _ = io.WriteString(w, `{"error":"quota exhausted"}`)
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if backup.Add(1) == 1 {
			w.WriteHeader(503)
			_, _ = io.WriteString(w, `{"error":"try again"}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"id":"1","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"}}]}

data: {"id":"1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":4}}

data: [DONE]

`)
	}))
	defer second.Close()
	for i, url := range []string{first.URL, second.URL} {
		_, err = s.SaveLLMProfile(ctx, &db.LLMProfile{Name: []string{"primary", "backup"}[i], Model: "test", APIKey: "fixture", BaseURL: url, Streaming: true, Format: "openai", Priority: i * 10, IsDefault: i == 0})
		must(err)
	}
	engine := execution.Engine{Store: s, LLMLimiters: execution.NewLimiterCache()}
	pool, models := engine.ResolveLLMPool(ctx, db.AgentRole{})
	if len(models) != 2 {
		t.Fatal(len(models))
	}
	budget := execution.WithResearchMeter(ctx, s, fire.Task, false, nil)
	req := llm.CompletionRequest{MaxTokens: 128, Messages: []llm.Message{llm.UserText("ping")}}
	for _, err := range pool.Stream(budget, req) {
		must(err)
	}
	dashboard, err := s.ResearchDashboard(ctx, draft.Project, 0)
	must(err)
	var counts struct{ Calls, Estimated int }
	must(json.Unmarshal(dashboard.Fires[0], &counts))
	if primary.Load() != 1 || backup.Load() != 2 || counts.Calls != 3 || counts.Estimated != 2 {
		t.Fatalf("wire %d/%d ledger %s", primary.Load(), backup.Load(), dashboard.Fires[0])
	}
	// No model request can be issued after the final regular reservation.
	_, err = s.ReserveResearchCall(ctx, fire.Task, "test", db.ModelPricing{}, 1, 1, false)
	must(err)
	if _, _, _, err = pool.Complete(budget, req); err == nil || primary.Load()+backup.Load() != 3 {
		t.Fatal("limit bypass", err)
	}
}

func TestM3ScheduledDispatch(t *testing.T) {
	ctx, s, draft := m3RuntimeFixture(t)
	past := time.Now().Add(-8 * 24 * time.Hour)
	p, err := s.SaveResearchPlan(ctx, draft, past)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SwitchResearchPlan(ctx, p.Project, p.ID, p.Revision, true, past); err != nil {
		t.Fatal(err)
	}
	live := NewLiveEngine(s, execution.Engine{Store: s, DataDir: t.TempDir()}, nil)
	defer live.Shutdown()
	run, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); live.RunResearchSchedules(run) }()
	defer func() { cancel(); <-done }()
	for until := time.Now().Add(4 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if n, _, _ := live.RuntimeCounts(); n != 1 {
			continue
		}
		d, err := s.ResearchDashboard(ctx, p.Project, 0)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, raw := range d.Fires {
			var f db.ResearchFire
			if err = json.Unmarshal(raw, &f); err != nil {
				t.Fatal(err)
			}
			if f.Task > 0 {
				count++
			}
		}
		if count != 1 || !d.Plans[0].Next.After(time.Now()) {
			t.Fatal("expected a single new period", d)
		}
		return
	}
	t.Fatal("scheduler did not start live engine")
}

func TestM3StreamMissingInputTokensFallback(t *testing.T) {
	ctx, s, draft := m3RuntimeFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	draft.Config.Limits.Calls = 0
	draft.Config.Limits.Tokens = 0
	draft.Config.Limits.Minutes = 0
	plan, err := s.SaveResearchPlan(ctx, draft, time.Now())
	must(err)
	fire, err := s.DispatchResearch(ctx, draft.Project, plan.ID, plan.Revision, "missing-usage", time.Now())
	must(err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"id":"1","choices":[{"index":0,"delta":{"role":"assistant","content":"hello world"}}]}

data: {"id":"1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":0,"completion_tokens":5}}

data: [DONE]

`)
	}))
	defer srv.Close()
	_, err = s.SaveLLMProfile(ctx, &db.LLMProfile{Name: "no-input", Model: "glm-test", APIKey: "fixture", BaseURL: srv.URL, Streaming: true, Format: "openai", Priority: 1, IsDefault: true})
	must(err)
	engine := execution.Engine{Store: s, LLMLimiters: execution.NewLimiterCache()}
	pool, _ := engine.ResolveLLMPool(ctx, db.AgentRole{})
	budget := execution.WithResearchMeter(ctx, s, fire.Task, false, nil)
	req := llm.CompletionRequest{MaxTokens: 32768, Messages: []llm.Message{llm.UserText("ping")}}
	for _, err := range pool.Stream(budget, req) {
		must(err)
	}
	dashboard, err := s.ResearchDashboard(ctx, draft.Project, 0)
	must(err)
	var counts struct{ Calls, Estimated, Tokens int }
	must(json.Unmarshal(dashboard.Fires[0], &counts))
	if counts.Calls != 1 || counts.Estimated != 0 || counts.Tokens <= 0 || counts.Tokens >= 32768 {
		t.Fatalf("expected settled fallback usage releasing MaxTokens reserve, got %s", dashboard.Fires[0])
	}
}
