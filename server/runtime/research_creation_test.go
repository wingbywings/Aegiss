package runtimeapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func planningFixture(t *testing.T, s *db.AegissStore) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if bytes.Contains(raw, []byte("PRIVATE_DATA")) {
			t.Error("unredacted input")
		}
		var req struct {
			Tools []any  `json:"tools"`
			Model string `json:"model"`
		}
		if err := json.Unmarshal(raw, &req); err != nil || len(req.Tools) > 0 || req.Model != "fixture" {
			t.Error("unexpected provider request", err)
		}
		content := `{"reply":"Please review PRIVATE_DATA","draft":{"title":"Weekly tools","subjects":["编辑器 A","Editor B"],"metrics":["月费（元）","Features"],"sources":["https://example.org/prices"],"instructions":"Check official prices","weekly":{"weekday":3,"at":"14:30"}}}`
		if bytes.Contains(raw, []byte("bad-output")) {
			content = `{"reply":"bad","draft":{"title":"bad","auto_start":true}}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "test", "object": "chat.completion", "model": "fixture", "choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": content}}}, "usage": map[string]int{"prompt_tokens": 30, "completion_tokens": 50}})
	}))
	t.Cleanup(model.Close)
	if _, err := s.SaveLLMProfile(t.Context(), &db.LLMProfile{Name: "planning-only", Model: "fixture", APIKey: "sample", BaseURL: model.URL, Format: "openai", IsDefault: true}); err != nil {
		t.Fatal(err)
	}
	return &calls
}

func TestP15PlanningHTTP(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	engine := execution.Engine{Store: s, DataDir: t.TempDir(), LLMLimiters: execution.NewLimiterCache(), ProjectRedactor: func(_ context.Context, id int64) (func(string) string, error) {
		if id != p.Project {
			t.Error("wrong redaction domain")
		}
		return func(v string) string { return strings.ReplaceAll(v, "PRIVATE_DATA", "[hidden]") }, nil
	}}
	live := NewLiveEngine(s, engine, nil)
	defer live.Shutdown()
	h := NewAegissHandler(engine, "test", nil, ResourceBindings{Live: live})
	digest := sha256.Sum256([]byte("test-session"))
	if err := s.SaveSession(ctx, digest[:], time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	root := "/api/v1/projects/" + itoa(p.Project) + "/research"
	call := func(path, body string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", "confirm-once")
		if want != 401 {
			r.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "test-session"})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s expected %d got %d %s", path, want, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	draft := root + "/draft"
	prompt := `{"message":"Track PRIVATE_DATA pricing"}`
	call(draft, prompt, 401)
	call(draft, `{"message":" " }`, 422)
	call(draft, `{"message":"x","auto_start":true}`, 400)
	call(draft, prompt, 503)
	calls := planningFixture(t, s)
	bind := func(version int, name string, lock bool) {
		if _, err := s.SaveRoleModels(ctx, []db.RoleModel{{Key: "research_planner", Version: version, Model: name, Locked: lock, ThinkingDisabled: true}}); err != nil {
			t.Fatal(err)
		}
	}
	bind(1, "missing-model", true)
	call(draft, prompt, 503)
	call("/api/v1/projects/"+itoa(p.Project+999)+"/research/draft", prompt, 404)
	if calls.Load() != 0 {
		t.Fatal("locked model bypassed")
	}
	bind(2, "missing-model", false)
	var proposal agentrt.ResearchProposal
	raw := call(draft, prompt, 200)
	if bytes.Contains(raw, []byte("PRIVATE_DATA")) || json.Unmarshal(raw, &proposal) != nil || proposal.Draft == nil || calls.Load() != 1 {
		t.Fatal(string(raw))
	}
	raw = call(draft, `{"message":"bad-output"}`, 502)
	if !bytes.Contains(raw, []byte(`"reason":"The model returned an invalid research draft"`)) {
		t.Fatal(string(raw))
	}
	if all, err := s.ListResearch(ctx, p.Project); err != nil || len(all) != 1 {
		t.Fatal("draft wrote to series", err)
	}
	if db.SessionAgentKey("research_planner") != "research_planner" || db.ValidAgentTemplateKey("research_planner") {
		t.Fatal("research_planner should be a built-in session role and reserved template key")
	}
	proposal.Draft.Title = "Edited title"
	body, _ := json.Marshal(map[string]any{"brief": proposal.Draft, "auto_start": false})
	var first, second struct {
		Task   db.Exploration
		Period db.ResearchPeriod
		Series db.ResearchSeries
	}
	for _, dest := range []any{&first, &second} {
		if err := json.Unmarshal(call(root, string(body), 201), dest); err != nil {
			t.Fatal(err)
		}
	}
	if first.Task.ID == 0 || first.Task.Status != "paused" || first.Task.ID != second.Task.ID || first.Series.Title != "Edited title" {
		t.Fatalf("creation %#v", first.Series)
	}
	var frozen db.FrozenResearchInput
	if json.Unmarshal(first.Period.FrozenInput, &frozen) != nil || frozen.Weekly == nil || frozen.Weekly.Weekday != 3 || frozen.Scope.Products[1].ID != "p2" || frozen.Scope.Metrics[0].ID != "m1" || !frozen.Scope.Sources[0].Required {
		t.Fatal(string(first.Period.FrozenInput))
	}
	call(root, strings.Replace(string(body), "Edited title", "Different", 1), 409)
	call(root, `{"brief":{"title":"A","subjects":["a","a"],"metrics":["value"]}}`, 422)
	d, err := s.ResearchDashboard(ctx, p.Project, 0)
	if err != nil || len(d.Plans)+len(d.Fires) != 0 {
		t.Fatal("schedule activated", err)
	}
}
