package runtimeapi

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/sandbox"
)

func TestTrustProxyOriginAndHTTPS(t *testing.T) {
	webhookSecret := strings.Repeat("w", 32)
	bindings := ResourceBindings{
		Webhooks: map[int64][32]byte{1: sha256.Sum256([]byte(webhookSecret))},
	}

	t.Run("trust_proxy_disabled_rejects_https_origin_over_http", func(t *testing.T) {
		h := NewAegissHandler(execution.Engine{}, "test", nil, bindings)
		req := httptest.NewRequest(http.MethodPost, "http://aegiss.example.com/api/v1/webhooks/projects/1", strings.NewReader(`{}`))
		req.Host = "aegiss.example.com"
		req.Header.Set("Host", "aegiss.example.com")
		req.Header.Set("Origin", "https://aegiss.example.com")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "origin_denied") {
			t.Fatalf("expected 403 origin_denied, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("trust_proxy_enabled_accepts_https_origin", func(t *testing.T) {
		b := bindings
		b.TrustProxy = true
		h := NewAegissHandler(execution.Engine{}, "test", nil, b)
		req := httptest.NewRequest(http.MethodPost, "http://aegiss.example.com/api/v1/webhooks/projects/1", strings.NewReader(`{}`))
		req.Host = "aegiss.example.com"
		req.Header.Set("Origin", "https://aegiss.example.com")
		req.Header.Set("X-Forwarded-Proto", "https, http")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusForbidden {
			t.Fatalf("expected Origin to be accepted under TrustProxy, got 403: %s", rec.Body.String())
		}
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 webhook_token_required after Origin passes, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("requestIsHTTPS_checks_TLS_and_trustProxy", func(t *testing.T) {
		untrusted := &aegissAPI{trustProxy: false}
		r := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
		r.Header.Set("X-Forwarded-Proto", "https")
		if untrusted.requestIsHTTPS(r) {
			t.Fatal("untrusted proxy must ignore X-Forwarded-Proto")
		}
		r.TLS = &tls.ConnectionState{}
		if !untrusted.requestIsHTTPS(r) {
			t.Fatal("direct TLS connection must report HTTPS")
		}

		trusted := &aegissAPI{trustProxy: true}
		r2 := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
		r2.Header.Set("X-Forwarded-Proto", "HTTPS")
		if !trusted.requestIsHTTPS(r2) {
			t.Fatal("trusted proxy must recognize X-Forwarded-Proto: HTTPS")
		}
	})
}

func TestClientIPTrustBoundary(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/sessions", nil)
	req.RemoteAddr = "10.0.0.5:43210"
	req.Header.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.5")
	req.Header.Set("X-Real-IP", "198.51.100.7")

	if got := clientIP(req, false); got != "10.0.0.5" {
		t.Fatalf("untrusted clientIP = %q, want 10.0.0.5", got)
	}
	if got := clientIP(req, true); got != "203.0.113.9" {
		t.Fatalf("trusted clientIP = %q, want 203.0.113.9", got)
	}
}

func TestAuthRateLimiterLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	lim := newAuthRateLimiter(3, time.Minute, 2, 5*time.Minute)
	lim.now = func() time.Time { return now }

	// Request-rate limit per IP
	for i := 0; i < 3; i++ {
		if ok, _ := lim.Allow("192.0.2.1"); !ok {
			t.Fatalf("request %d should be allowed", i+1)
		}
	}
	if ok, retry := lim.Allow("192.0.2.1"); ok || retry <= 0 {
		t.Fatalf("4th request should be rate limited, got ok=%v retry=%v", ok, retry)
	}
	// Separate IP is unaffected
	if ok, _ := lim.Allow("192.0.2.2"); !ok {
		t.Fatal("other IP should not be affected")
	}

	// Failure lockout and reset on success
	lim.RecordFailure("192.0.2.2")
	lim.RecordFailure("192.0.2.2")
	if ok, _ := lim.Allow("192.0.2.2"); ok {
		t.Fatal("IP should be locked after maxFails")
	}
	lim.ResetFailures("192.0.2.2")
	if ok, _ := lim.Allow("192.0.2.2"); !ok {
		t.Fatal("IP should be unlocked after ResetFailures")
	}

	// Window expiration restores quota
	now = now.Add(61 * time.Second)
	if ok, _ := lim.Allow("192.0.2.1"); !ok {
		t.Fatal("quota should reset after reqWindow elapses")
	}
}

func TestMCPRateLimitsRepeatedInvalidTokens(t *testing.T) {
	readTok := strings.Repeat("r", 32)
	h := NewAegissHandler(execution.Engine{}, "test", nil, ResourceBindings{
		Lookup: func(key string) string {
			if key == "AEGISS_MCP_READ_TOKEN" {
				return readTok
			}
			return ""
		},
	})

	for i := 0; i < 20; i++ {
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		req.RemoteAddr = "198.51.100.42:1234"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer invalid-token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got status %d, want 401", i+1, rec.Code)
		}
	}

	// 21st request from same IP must be blocked with 429 before auth check.
	req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.RemoteAddr = "198.51.100.42:5678"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+readTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after 20 failures, got %d: %s", rec.Code, rec.Body.String())
	}
	retrySecs, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || retrySecs < 1 {
		t.Fatalf("expected valid Retry-After header, got %q", rec.Header().Get("Retry-After"))
	}

	// Different IP with valid token succeeds.
	okReq := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	okReq.RemoteAddr = "198.51.100.99:5678"
	okReq.Header.Set("Content-Type", "application/json")
	okReq.Header.Set("Authorization", "Bearer "+readTok)
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid IP, got %d: %s", okRec.Code, okRec.Body.String())
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := NewAegissHandler(execution.Engine{}, "test", nil, ResourceBindings{})

	apiReq := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/projects", nil)
	apiRec := httptest.NewRecorder()
	h.ServeHTTP(apiRec, apiReq)
	for _, want := range []struct {
		header string
		sub    string
	}{
		{"X-Content-Type-Options", "nosniff"},
		{"X-Frame-Options", "SAMEORIGIN"},
		{"Referrer-Policy", "same-origin"},
		{"Permissions-Policy", "camera=()"},
		{"Content-Security-Policy", "frame-ancestors 'self'"},
	} {
		if got := apiRec.Header().Get(want.header); !strings.Contains(got, want.sub) {
			t.Errorf("API %s = %q, expected %q", want.header, got, want.sub)
		}
	}

	uiReq := httptest.NewRequest(http.MethodGet, "http://localhost/tasks/", nil)
	uiRec := httptest.NewRecorder()
	h.ServeHTTP(uiRec, uiReq)
	csp := uiRec.Header().Get("Content-Security-Policy")
	for _, directive := range []string{"default-src 'self'", "object-src 'none'", "frame-ancestors 'self'"} {
		if !strings.Contains(csp, directive) {
			t.Errorf("UI CSP %q missing %q", csp, directive)
		}
	}
}

func TestNewAegissHandlerBlocksSandboxSourceIP(t *testing.T) {
	dockerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/_ping"):
			_, _ = w.Write([]byte("OK"))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/networks/"):
			_, _ = w.Write([]byte(`{"Name":"aegiss-sandbox","IPAM":{"Config":[{"Subnet":"172.30.0.0/16","Gateway":"172.30.0.1"}]}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/containers/json"):
			_ = json.NewEncoder(w).Encode([]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer dockerSrv.Close()

	sb, err := sandbox.New(sandbox.Config{
		Mode:        sandbox.ModeDocker,
		DockerHost:  dockerSrv.URL,
		Network:     "aegiss-sandbox",
		InstanceID:  "sec-test",
		DataDir:     t.TempDir(),
		HostDataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sb.ReconcileOnStartup(t.Context(), map[string]bool{}, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	h := NewAegissHandler(execution.Engine{Sandbox: sb}, "test", nil, ResourceBindings{})

	for _, path := range []string{"/api/health", "/api/v1/sessions", "/api/v1/mcp"} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8585"+path, nil)
		if path == "/api/health" {
			req.Method = http.MethodGet
		}
		req.RemoteAddr = "172.30.0.5:54321"
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "sandbox_access_forbidden") {
			t.Errorf("sandbox IP %s: got %d (%s), want 403 sandbox_access_forbidden", path, rec.Code, rec.Body.String())
		}
	}

	for _, allowedAddr := range []string{"172.30.0.1:54321", "127.0.0.1:54321"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8585/api/v1/projects", nil)
		req.RemoteAddr = allowedAddr
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "sandbox_access_forbidden") {
			t.Errorf("allowed IP %s was wrongly blocked as sandbox source", allowedAddr)
		}
	}
}
