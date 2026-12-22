package runtimeapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	pw "github.com/wingbywings/Aegiss/internal/priceworker"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

type m4Env struct {
	ctx     context.Context
	store   *db.AegissStore
	live    *LiveEngine
	handler http.Handler
	dir     string
	project int64
	calls   atomic.Int32
}

func m4Setup(t *testing.T) *m4Env { return m4Fixture(t, true) }
func m4Fixture(t *testing.T, withModel bool) *m4Env {
	t.Helper()
	ctx, s := openRuntimeTestStore(t)
	m4Check(t, s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "comparisons", "price")
	m4Check(t, err)
	x := &m4Env{ctx: ctx, store: s, dir: t.TempDir(), project: p.ID}
	if withModel {
		// Pinned model fixture deliberately claims success for two incorrect reports.
		model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			x.calls.Add(1)
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				Tools    []any
				Messages []struct{ Content string }
				Max      int `json:"max_tokens"`
			}
			if json.Unmarshal(raw, &req) != nil || len(req.Tools) != 0 || req.Max != pw.MaxOutput || len(req.Messages) != 2 || req.Messages[0].Content != pw.System || bytes.Contains(raw, []byte("PRIVATE")) {
				t.Error("unexpected request", string(raw))
			}
			text := `[{"id":"alpha","delta":25},{"id":"beta","delta":-25},{"id":"gamma","delta":0}]`
			switch {
			case bytes.Contains(raw, []byte("monthly")):
				text = `[{"id":"monthly","delta":-1200}]`
			case bytes.Contains(raw, []byte("free")):
				text = `[{"id":"free","delta":0}]`
			case bytes.Contains(raw, []byte("wrong")):
				text = `[{"id":"wrong","delta":0}]`
			case bytes.Contains(raw, []byte("fake")):
				text = `{"status":"done","receipt_ids":[999],"path":"../outside"}`
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "fixture", "object": "chat.completion", "model": "fixture", "choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": text}}}, "usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 25}})
		}))
		t.Cleanup(model.Close)
		_, err = s.SaveLLMProfile(ctx, &db.LLMProfile{Name: "fixture", Model: "fixture", APIKey: "fixture", BaseURL: model.URL, Format: "openai", IsDefault: true, Priced: true, InputMicros: 1, OutputMicros: 2})
		m4Check(t, err)
	}
	eng := execution.Engine{Store: s, DataDir: x.dir, LLMLimiters: execution.NewLimiterCache()}
	x.live = NewLiveEngine(s, eng, nil)
	t.Cleanup(x.live.Shutdown)
	x.handler = NewAegissHandler(eng, "test", nil, ResourceBindings{Live: x.live})
	hash := sha256.Sum256([]byte("fixture"))
	m4Check(t, s.SaveSession(ctx, hash[:], time.Now().Add(time.Hour)))
	return x
}
func (x *m4Env) task(t *testing.T) *db.Exploration {
	e, err := x.store.CreateExploration(x.ctx, x.project, nil, "PRIVATE task context", "Compare fixture prices", 1, 0)
	m4Check(t, err)
	return e
}
func (x *m4Env) request(t *testing.T, e *db.Exploration, body, key string, status int) []byte {
	t.Helper()
	return x.call(t, e, "price-comparisons", body, key, status)
}
func (x *m4Env) call(t *testing.T, e *db.Exploration, endpoint, body, key string, status int) []byte {
	t.Helper()
	method := "POST"
	if body == "" {
		method = "GET"
	}
	r := httptest.NewRequest(method, fmt.Sprintf("/api/v1/explorations/%d/%s", e.ID, endpoint), strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if key != "anonymous" {
		r.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "fixture"})
	}
	r.Header.Set("Idempotency-Key", key)
	rec := httptest.NewRecorder()
	x.handler.ServeHTTP(rec, r)
	if rec.Code != status {
		t.Fatalf("got %d want %d: %s", rec.Code, status, rec.Body.String())
	}
	return rec.Body.Bytes()
}
func (x *m4Env) execute(t *testing.T, e *db.Exploration) *db.ExplorationNode {
	t.Helper()
	g := x.store.ExplorationGraph(e.ID)
	n, err := g.ClaimNextIntent(x.ctx, "work#1")
	m4Check(t, err)
	if n == nil {
		t.Fatal("no claim")
	}
	rt := &expRuntime{ctx: x.ctx, works: map[int64]context.CancelCauseFunc{}}
	rt.renewExec()
	defer rt.cancelExec(nil)
	x.live.executeClaimedIntent(rt, e, n, n.Owner)
	got, err := g.GetNode(x.ctx, n.ID)
	m4Check(t, err)
	return got
}
func priceBody(backend, rows string) string {
	return fmt.Sprintf(`{"revision":1,"backend":%q,"currency":"USD","rows":%s}`, backend, rows)
}

const smallPrices = `[{"id":"free","before":0,"after":0}]`

func TestM4Routing(t *testing.T) {
	x := m4Setup(t)
	e := x.task(t)
	g := x.store.ExplorationGraph(e.ID)
	t.Setenv("AEGISS_CLAUDE_CODE_BIN", "")
	body := priceBody(pw.Native, smallPrices)
	x.request(t, e, body, "anonymous", 401)
	x.request(t, e, body, "", 422)
	x.request(t, e, priceBody(pw.Claude, smallPrices), "external", 409)
	x.request(t, e, priceBody("other", smallPrices), "unknown", 422)
	a := x.request(t, e, body, "one", 202)
	if !bytes.Equal(a, x.request(t, e, body, "one", 202)) {
		t.Fatal("replay changed ID")
	}
	x.request(t, e, priceBody(pw.Native, `[{"id":"b","before":0,"after":0}]`), "one", 409)
	_, err := x.store.SaveApprovalRule(x.ctx, &db.ApprovalRule{Name: "check external writes", ToolPattern: "Write", ToolMatch: "glob", ArgPattern: "prices-", MatchType: "string", Action: "ask", Enabled: true, Priority: 200})
	m4Check(t, err)
	x.live.coordinator.InvalidateCache()
	n := x.execute(t, e)
	if n.State != "blocked" || x.calls.Load() != 0 {
		t.Fatal("approval bypass", n)
	}
	_, err = g.AddNode(x.ctx, "goal", map[string]any{"summary": "explicit acceptance", "acceptance": db.Acceptance{Confirm: true}}, 0, "open", "user")
	m4Check(t, err)
	x.request(t, e, body, "two", 409)
	// The origin column, not a model-written payload field, selects the backend.
	worker := x.live.workerExecutor(e, &db.ExplorationNode{Origin: "planner", Payload: n.Payload}, "work#1", resolvedLLM{}, nil, 1, time.Second)
	if _, ok := worker.(*priceExecutor); ok {
		t.Fatal("planner opted into trial")
	}
}

func TestM4Native(t *testing.T) { m4Comparison(t, pw.Native) }
func TestM4ClaudeComparison(t *testing.T) {
	path := os.Getenv("AEGISS_TEST_CLAUDE_BIN")
	if path == "" {
		t.Skip("set AEGISS_TEST_CLAUDE_BIN for real CLI comparison")
	}
	t.Setenv("AEGISS_CLAUDE_CODE_BIN", path)
	m4Comparison(t, pw.Claude)
}

func m4Comparison(t *testing.T, backend string) {
	x := m4Setup(t)
	type sample struct{ rows, contains string }
	cases := []sample{
		{`[{"id":"alpha","before":100,"after":125},{"id":"beta","before":125,"after":100},{"id":"gamma","before":100,"after":100}]`, "| beta | 125 | 100 | -25 |"},
		{`[{"id":"monthly","before":1200,"after":0}]`, "| monthly | 1200 | 0 | -1200 |"},
		{smallPrices, "| free | 0 | 0 | +0 |"},
		{`[{"id":"wrong","before":1,"after":50}]`, ""},
		{`[{"id":"fake","before":0,"after":30}]`, ""},
	}
	var passed, falseDone, completed, priced, interventions int
	var elapsed, micros int64
	for _, tc := range cases {
		e := x.task(t)
		g := x.store.ExplorationGraph(e.ID)
		goal, err := g.AddNode(x.ctx, "goal", map[string]any{"summary": "Verify price differences"}, 0, "open", "user")
		m4Check(t, err)
		x.request(t, e, priceBody(backend, tc.rows), "one", 202)
		start := time.Now()
		n := x.execute(t, e)
		elapsed += time.Since(start).Microseconds()
		var d struct{ Items []struct{ Result pw.Result } }
		raw := x.request(t, e, "", "read", 200)
		m4Check(t, json.Unmarshal(raw, &d))
		if len(d.Items) != 1 {
			t.Fatal(string(raw))
		}
		result := d.Items[0].Result
		if !result.Claimed || result.Attempt != n.AttemptID || result.Calls != 1 || result.Backend != backend || result.Usage.InputTokens != 100 || result.Usage.OutputTokens != 25 {
			t.Fatalf("unexpected outcome %s", raw)
		}

		if result.Cost != nil {
			micros += *result.Cost
			priced++
		}
		nodes, err := g.ListNodes(x.ctx)
		m4Check(t, err)
		for _, node := range nodes {
			if node.Kind == "hint" && node.Origin != "planner" {
				interventions++
			}
		}
		receipts, err := g.Receipts(x.ctx, 0)
		m4Check(t, err)
		if n.State == "done" {
			completed++
			if tc.contains == "" {
				falseDone++
			}
		}
		if tc.contains == "" {
			if n.State != "blocked" || result.Verified || len(receipts) != 0 || result.Fact != 0 {
				t.Fatal("false completion", string(raw))
			}
			continue
		}
		if n.State != "done" || !result.Verified || len(receipts) != 1 || receipts[0].ID != result.Receipt || receipts[0].Attempt != n.AttemptID {
			t.Fatal(string(raw), receipts)
		}
		file := filepath.Join(x.dir, "explorations", itoa(e.ID), result.Delivery)
		data, err := os.ReadFile(file)
		m4Check(t, err)
		if !strings.Contains(string(data), tc.contains) || receipts[0].Digest != toolreceipt.Hash(data) {
			t.Fatal("delivery mismatch", string(data))
		}
		proof := execution.WithTaskReports(x.ctx, x.dir, nil)
		m4Check(t, g.ProveGoal(proof, goal, []int64{result.Fact}, "verified"))
		m4Check(t, x.store.SetExplorationStatus(proof, e.ID, "achieved", "verified"))
		_, saved, err := g.Delivery(proof, goal, result.Fact)
		m4Check(t, err)
		if !bytes.Equal(saved, data) {
			t.Fatal("snapshot mismatch")
		}
		passed++
	}
	if passed != 3 || falseDone != 0 || x.calls.Load() != 5 || priced != 5 || micros != 750 {
		t.Fatal(passed, falseDone, x.calls.Load(), priced, micros)
	}
	t.Logf("M4 %s samples=%d first_pass=%d/%d false_completion=%d/%d rejected_invalid=2/2 interventions=%d elapsed_ms=%d cost_micros=%d cost_per_pass=%d coverage=%d/%d", backend, len(cases), passed, len(cases), falseDone, completed, interventions, elapsed/1000, micros, micros/int64(passed), priced, len(cases))
}

func TestM4RecoveryAndDelivery(t *testing.T) {
	x := m4Setup(t)
	ctx := x.ctx
	e := x.task(t)
	body := priceBody(pw.Native, smallPrices)
	g := x.store.ExplorationGraph(e.ID)
	x.request(t, e, body, "crash", 202)
	n, err := g.ClaimNextIntent(ctx, "work#1")
	m4Check(t, err)
	m4Check(t, g.CheckOperatorClaim(ctx, n, true))
	_, err = g.ResetRunningIntents(ctx)
	m4Check(t, err)
	if g.CheckOperatorClaim(ctx, n, false) == nil {
		t.Fatal("stale attempt")
	}
	retried := x.execute(t, e)
	if retried.State != "blocked" || x.calls.Load() != 0 {
		t.Fatal("replayed an uncertain dispatch")
	}
	x.request(t, e, body, "retry", 202)
	finished := x.execute(t, e)
	if finished.State != "done" {
		t.Fatal(finished.BlockedReason)
	}
	receipts, err := g.Receipts(ctx, 0)
	m4Check(t, err)
	if len(receipts) != 1 {
		t.Fatal(receipts)
	}
	var fact int64
	nodes, err := g.ListNodes(ctx)
	m4Check(t, err)
	for _, node := range nodes {
		if node.AttemptID == finished.AttemptID && node.Kind == "fact" {
			fact = node.ID
		}
	}
	if fact == 0 {
		t.Fatal("missing observed fact")
	}
	goal, err := g.AddNode(ctx, "goal", map[string]any{"summary": "Check price"}, 0, "open", "user")
	m4Check(t, err)
	proof := execution.WithTaskReports(ctx, x.dir, nil)
	m4Check(t, g.ProveGoal(proof, goal, []int64{fact}, "reviewed"))
	dir := filepath.Join(x.dir, "explorations", itoa(e.ID))
	file := filepath.Join(dir, receipts[0].Target)
	if _, err = writeOperatorFile(ctx, dir, receipts[0].Target, []byte("overwrite")); err == nil {
		t.Fatal("overwrote an earlier delivery")
	}
	m4Check(t, os.WriteFile(file, []byte("changed"), 0600))
	if _, err := g.RecordVerifiedDelivery(db.WithExecution(proof, finished.Revision, finished.AttemptID), finished.ID, finished.Owner, receipts[0].Target, "stale", receipts[0].Digest, receipts[0].ID); err == nil || !strings.Contains(err.Error(), "no longer matches") {
		t.Fatal("digest mismatch was not detected", err)
	}
	if x.store.SetExplorationStatus(proof, e.ID, "achieved", "stale") == nil {
		t.Fatal("accepted tampered file")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = writeOperatorFile(cancelled, dir, "late.md", []byte("late")); err == nil {
		t.Fatal("wrote after cancellation")
	}
	if _, err = os.Stat(filepath.Join(dir, "late.md")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	goalText := "revised"
	_, err = x.store.UpdateExplorationDetails(ctx, e.ID, &goalText, nil)
	m4Check(t, err)
	e, err = x.store.GetExploration(ctx, e.ID)
	m4Check(t, err)
	x.request(t, e, strings.Replace(body, `"revision":1`, `"revision":2`, 1), "retry", 409)
	if (db.ModelPricing{}).UsageCost(100, 25) != nil || (db.ModelPricing{Priced: true}).UsageCost(0, 25) != nil {
		t.Fatal("unknown pricing shown as zero")
	}
}
