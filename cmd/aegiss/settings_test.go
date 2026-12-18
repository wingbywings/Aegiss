package main

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/settings"
)

func TestModelTestFailureHidesConnectionDetails(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string
	}{
		{context.DeadlineExceeded, "timeout"},
		{context.Canceled, "canceled"},
		{&net.DNSError{Name: "private-host", Err: "lookup failed"}, "dns"},
		{&tls.CertificateVerificationError{Err: errors.New("private-certificate")}, "certificate"},
		{syscall.ECONNREFUSED, "refused"},
		{syscall.ECONNRESET, "reset"},
		{errors.New("private-proxy-error"), "network"},
	} {
		err := &url.Error{Op: "Post", URL: "https://private-user:private-key@private-host", Err: tc.err}
		reason, message := modelTestFailure(err, "")
		if reason != tc.reason || message == "" || strings.Contains(message, "private") {
			t.Errorf("want %s, got %q %q", tc.reason, reason, message)
		}
	}
}

func TestSettingsActivation(t *testing.T) {
	_, state := (settings.Document{Values: settings.Values{}}).Resolve(nil)
	for _, field := range state.Fields {
		t.Setenv(field.Key, "")
	}
	m := runtimeManager{file: settings.File{Dir: t.TempDir(), Instance: "test"}}
	if err := m.start(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	defer m.close()
	const key = "AEGISS_CREDENTIAL_KEY"
	generated := m.host[key]
	if generated == "" || m.current.engine.MCPVault == nil || m.doc.Values[key] != "" {
		t.Fatal("expected a host-managed vault")
	}
	snapshot, _ := json.Marshal(m.settingsSnapshot())
	if strings.Contains(string(snapshot), generated) {
		t.Fatal("generated key in settings response")
	}
	if _, err := m.doc.Patch(m.host, settings.Values{key: ""}); !errors.Is(err, settings.ErrInvalid) {
		t.Fatal("automatic key was editable")
	}
	for _, route := range []string{"GET /api/v1/settings", "POST /api/v1/settings/test", "PATCH /api/v1/settings"} {
		method, path, _ := strings.Cut(route, " ")
		w := httptest.NewRecorder()
		m.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != 401 {
			t.Fatalf("unauthenticated %s: %d", route, w.Code)
		}
	}
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Error("missing API key")
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	apply := func(method string, revision int, changes settings.Values, expected int) {
		t.Helper()
		req := settingsRequest{Revision: &revision, Changes: changes}
		if method == "POST" {
			req.Model = "LLM"
		}
		raw, _ := json.Marshal(req)
		r := httptest.NewRequest(method, "/api/v1/settings", strings.NewReader(string(raw)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		m.settings(w, r)
		if w.Code != expected || strings.Contains(w.Body.String(), "test-secret") {
			t.Fatalf("status %d, expected %d or secret leak", w.Code, expected)
		}
	}
	cfg := settings.Values{"AEGISS_LLM_PROVIDER": "openai", "AEGISS_LLM_MODEL": "primary", "AEGISS_LLM_API_KEY": "test-secret", "AEGISS_LLM_BASE_URL": server.URL + "/v1", "AEGISS_LLM_INPUT_MICROS": "2", "AEGISS_LLM_OUTPUT_MICROS": "5"}
	apply("PATCH", 0, settings.Values{"AEGISS_LLM_CALL_TIMEOUT": "9s"}, 422)
	apply("POST", 0, cfg, 204)
	if calls.Load() != 1 || m.doc.Revision != 0 || m.current.engine.Planner != nil {
		t.Fatal("test persisted changes")
	}
	old := m.acquire()
	live := m.live
	var closed bool
	old.cleanup = append(old.cleanup, func() { closed = true })
	apply("PATCH", 0, cfg, 200)
	if m.live != live || old.engine.Sandbox != m.current.engine.Sandbox {
		t.Fatal("settings update replaced running ReAct services")
	}
	if old.engine.Planner != nil || closed {
		t.Fatal("active work interrupted")
	}
	old.release()
	if !closed {
		t.Fatal("previous generation not retired")
	}
	apply("PATCH", 0, cfg, 409)
	apply("PATCH", 1, settings.Values{"AEGISS_JUDGE_PROVIDER": "openai", "AEGISS_JUDGE_API_KEY": "test-secret", "AEGISS_JUDGE_MODEL": "primary"}, 422)
	apply("PATCH", 1, settings.Values{"AEGISS_LLM_BASE_URL": "https://changed.invalid"}, 422)
	if m.doc.Revision != 1 || calls.Load() != 1 {
		t.Fatal("failed update committed or called provider")
	}
	restarted := runtimeManager{file: m.file}
	if err := restarted.start(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	defer restarted.close()
	if restarted.host[key] != generated || restarted.doc.Values[key] != "" {
		t.Fatal("vault key changed or copied into Web settings")
	}
	e, release := restarted.acquireEngine()
	defer release()
	if e.Model != "primary" || e.ModelCallTimeout() != 120*time.Second || len(e.PlanningModels) != 1 || e.PlanningModels[0].Price.Output != 5 {
		t.Fatal("runtime did not load settings")
	}
	apply("PATCH", 1, settings.Values{"AEGISS_LLM_PROVIDER": "", "AEGISS_LLM_API_KEY": ""}, 200)
	if m.current.engine.Planner != nil || m.doc.Values["AEGISS_LLM_API_KEY"] != "" {
		t.Fatal("model not cleared")
	}
}

func TestVaultKeySources(t *testing.T) {
	const key = "AEGISS_CREDENTIAL_KEY"
	_, state := (settings.Document{Values: settings.Values{}}).Resolve(nil)
	for _, field := range state.Fields {
		t.Setenv(field.Key, "")
	}
	for _, source := range []string{"probe", "web", "env"} {
		t.Run(source, func(t *testing.T) {
			m := runtimeManager{file: settings.File{Dir: t.TempDir(), Instance: "test"}}
			want := ""
			if source != "probe" {
				want = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("w", 32)))
				if err := m.file.Save(settings.Document{Revision: 1, Values: settings.Values{key: want}}); err != nil {
					t.Fatal(err)
				}
			}
			if source == "env" {
				want = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("e", 32)))
				t.Setenv(key, want)
			}
			if err := m.start(t.Context(), source == "probe"); err != nil {
				t.Fatal(err)
			}
			defer m.close()
			values, _ := m.doc.Resolve(m.host)
			if values[key] != want || (m.current.engine.MCPVault == nil) != (want == "") {
				t.Fatal("unexpected vault configuration")
			}
			if _, err := os.Stat(filepath.Join(m.file.Dir, ".credential-key")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unexpected automatic key file")
			}
		})
	}
}

func TestDiagnosticsRemoved(t *testing.T) {
	token := strings.Repeat("t", 32)
	t.Setenv("AEGISS_DIAGNOSTICS_TOKEN", token)
	m := runtimeManager{file: settings.File{Dir: t.TempDir(), Instance: "test"}}
	if err := m.start(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	defer m.close()
	req := httptest.NewRequest(http.MethodGet, "/api/diagnostics", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("old diagnostics endpoint returned %d", w.Code)
	}
}

func TestSettingsModelTestDiagnostics(t *testing.T) {
	_, state := (settings.Document{Values: settings.Values{}}).Resolve(nil)
	for _, field := range state.Fields {
		t.Setenv(field.Key, "")
	}
	for _, tc := range []struct {
		provider, base, path  string
		status                int
		body, reason, message string
	}{
		{"anthropic", "/", "/v1/messages", 404, `{"detail":"Not Found"}`, "http", "HTTP 404 Not Found"},
		{"openai", "/gateway/v1///", "/gateway/v1/chat/completions", 401, `{"error":{"message":"Bearer test-secret"}}`, "http", "HTTP 401 Unauthorized"},
		{"openai-responses", "/v1/", "/v1/responses", 429, "http://user:password@proxy", "http", "HTTP 429 Too Many Requests"},
		{"gemini", "/v1beta/", "/v1beta/models/test:generateContent", 503, "test-secret", "http", "HTTP 503 Service Unavailable"},
		{"anthropic", "", "/v1/messages", 200, `{"content":[{"type":"text","text":"OK"}]}`, "", ""},
		{"anthropic", "///", "/v1/messages", 200, `{"content":[],"stop_reason":"max_tokens"}`, "token_limit", "Reached the test token limit before returning text"},
		{"openai", "/v1/", "/v1/chat/completions", 200, `{"choices":[]}`, "empty_response", "The model returned no text"},
		{"anthropic", "/", "/v1/messages", 200, "<html>test-secret</html>", "invalid_response", "The response does not match the selected API protocol"},
	} {
		t.Run(tc.provider+"/"+tc.reason, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					t.Errorf("got %q, want %q", r.URL.Path, tc.path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			m := runtimeManager{doc: settings.Document{Values: settings.Values{
				"AEGISS_LLM_PROVIDER": tc.provider, "AEGISS_LLM_MODEL": "test",
				"AEGISS_LLM_BASE_URL": server.URL + tc.base, "AEGISS_LLM_API_KEY": "test-secret",
			}}}
			req := httptest.NewRequest("POST", "/api/v1/settings/test", strings.NewReader(`{"revision":0,"model":"LLM","changes":{}}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			m.settings(w, req)
			if tc.reason == "" {
				if w.Code != 204 {
					t.Fatalf("expected success, got %d %s", w.Code, w.Body)
				}
				return
			}
			var problem map[string]string
			if w.Code != 502 || json.Unmarshal(w.Body.Bytes(), &problem) != nil || len(problem) != 3 ||
				problem["code"] != "model_test_failed" || problem["reason"] != tc.reason || problem["message"] != tc.message {
				t.Fatalf("unexpected diagnostic: %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestDynamicModelActivation(t *testing.T) {
	_, state := (settings.Document{Values: settings.Values{}}).Resolve(nil)
	for _, field := range state.Fields {
		t.Setenv(field.Key, "")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	m := runtimeManager{file: settings.File{Dir: t.TempDir(), Instance: "test"}}
	if err := m.start(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	defer m.close()
	const added = "LLM_P_ABCDEFGHIJKL"
	changes := settings.Values{
		settings.ModelListKey:           "LLM," + added + ",LLM_FALLBACK",
		settings.PrimaryModelKey:        added,
		settings.FallbackOrderKey:       "LLM_FALLBACK,LLM",
		settings.ExcludedKey:            "LLM_FALLBACK",
		"AEGISS_LLM_PROVIDER":           "openai",
		"AEGISS_LLM_MODEL":              "legacy-primary",
		"AEGISS_LLM_API_KEY":            "test-secret",
		"AEGISS_LLM_BASE_URL":           server.URL + "/v1",
		"AEGISS_" + added + "_PROVIDER": "openai",
		"AEGISS_" + added + "_MODEL":    "added-primary",
		"AEGISS_" + added + "_API_KEY":  "test-secret",
		"AEGISS_" + added + "_BASE_URL": server.URL + "/v1",
		"AEGISS_LLM_FALLBACK_PROVIDER":  "openai",
		"AEGISS_LLM_FALLBACK_MODEL":     "excluded-fallback",
		"AEGISS_LLM_FALLBACK_API_KEY":   "test-secret",
		"AEGISS_LLM_FALLBACK_BASE_URL":  server.URL + "/v1",
	}
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		revision := 0
		raw, _ := json.Marshal(settingsRequest{Revision: &revision, Changes: changes, Model: added})
		if method == http.MethodPatch {
			raw, _ = json.Marshal(settingsRequest{Revision: &revision, Changes: changes})
		}
		req := httptest.NewRequest(method, "/api/v1/settings", strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		m.settings(w, req)
		expected := http.StatusNoContent
		if method == http.MethodPatch {
			expected = http.StatusOK
		}
		if w.Code != expected || strings.Contains(w.Body.String(), "test-secret") {
			t.Fatalf("%s dynamic model: %d %s", method, w.Code, w.Body)
		}
	}
	if m.doc.Revision != 1 || m.current.engine.Model != "added-primary" {
		t.Fatalf("dynamic primary was not activated: revision %d model %q", m.doc.Revision, m.current.engine.Model)
	}
	models := m.current.engine.PlanningModels
	if len(models) != 3 || models[0].Name != "added-primary" || models[1].Name != "legacy-primary" || models[2].Name != "excluded-fallback" || !models[2].Excluded {
		t.Fatalf("dynamic model chain = %+v", models)
	}
}
