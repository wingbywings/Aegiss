package egressproxy

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestValidateProxyURL(t *testing.T) {
	validCases := []string{
		"",
		"  ",
		"http://127.0.0.1:7890",
		"https://user:secret@proxy.example:8443",
		"socks5://127.0.0.1:1080",
		"socks5h://[::1]:1080/",
	}
	for _, raw := range validCases {
		if _, err := ValidateProxyURL(raw); err != nil {
			t.Errorf("ValidateProxyURL(%q) unexpectedly failed: %v", raw, err)
		}
	}

	invalidCases := []string{
		"127.0.0.1:7890",
		"ftp://127.0.0.1:21",
		"http://",
		"http://:7890",
		"http://proxy:",
		"http://proxy:0",
		"http://proxy:65536",
		"http://user:super-secret@proxy:bad",
		"http://user:super-secret@proxy/path",
		"http://user:super-secret@proxy?a=1",
		"http://user:super-secret@proxy#frag",
		"http://127.0.0.1:7890\n",
	}
	for _, raw := range invalidCases {
		_, err := ValidateProxyURL(raw)
		if !errors.Is(err, ErrInvalidProxy) {
			t.Errorf("ValidateProxyURL(%q) = %v, want ErrInvalidProxy", raw, err)
			continue
		}
		if strings.Contains(err.Error(), "super-secret") {
			t.Fatalf("ValidateProxyURL(%q) leaked credentials in error: %v", raw, err)
		}
	}
}

func TestResolveForURLPrecedenceAndBypass(t *testing.T) {
	t.Cleanup(ResetGlobal)
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:9001")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9001")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	targetPublic, _ := url.Parse("https://example.com/path")
	targetLoopback, _ := url.Parse("http://127.0.0.1:8080/search")
	targetSearx, _ := url.Parse("http://searxng:8080/search")
	targetInternal, _ := url.Parse("https://api.corp.local/v1")

	// 1. Without global proxy configured, falls back to environment proxy.
	ResetGlobal()
	if pu, err := ResolveForURL("", targetPublic); err != nil || pu == nil || pu.String() != "http://127.0.0.1:9001" {
		t.Fatalf("env fallback = (%v, %v)", pu, err)
	}

	// 2. Active global proxy overrides env proxy and respects NO_PROXY + loopback bypass.
	SetGlobal(Config{
		ProxyURL: "http://127.0.0.1:7890",
		NoProxy:  "searxng, .local",
	})
	if pu, err := ResolveForURL("", targetPublic); err != nil || pu == nil || pu.String() != "http://127.0.0.1:7890" {
		t.Fatalf("global proxy = (%v, %v)", pu, err)
	}
	if pu, err := ResolveForURL("", targetLoopback); err != nil || pu != nil {
		t.Fatalf("expected loopback bypass, got (%v, %v)", pu, err)
	}
	if pu, err := ResolveForURL("", targetSearx); err != nil || pu != nil {
		t.Fatalf("expected searxng NO_PROXY bypass, got (%v, %v)", pu, err)
	}
	if pu, err := ResolveForURL("", targetInternal); err != nil || pu != nil {
		t.Fatalf("expected .local NO_PROXY bypass, got (%v, %v)", pu, err)
	}

	// 3. Explicit override proxy beats global proxy (even for loopback targets).
	if pu, err := ResolveForURL("http://127.0.0.1:9999", targetLoopback); err != nil || pu == nil || pu.String() != "http://127.0.0.1:9999" {
		t.Fatalf("override proxy = (%v, %v)", pu, err)
	}

	// 4. Explicit empty SetGlobal clears env fallback? Wait: empty global ProxyURL falls through to env proxy if set.
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("HTTP_PROXY", "")
	SetGlobal(Config{ProxyURL: ""})
	if pu, err := ResolveForURL("", targetPublic); err != nil || pu != nil {
		t.Fatalf("expected direct when both global and env unset, got (%v, %v)", pu, err)
	}
}

func TestRewriteForDocker(t *testing.T) {
	cases := map[string]string{
		"":                                    "",
		"http://127.0.0.1:7890":               "http://host.docker.internal:7890",
		"http://localhost:7890":               "http://host.docker.internal:7890",
		"socks5://[::1]:1080":                 "socks5://host.docker.internal:1080",
		"http://user:pass@127.0.0.1:7890":     "http://user:pass@host.docker.internal:7890",
		"http://0.0.0.0:7890":                 "http://host.docker.internal:7890",
		"http://proxy.internal:3128":          "http://proxy.internal:3128",
		"http://host.docker.internal:6152":    "http://host.docker.internal:6152",
	}
	for in, want := range cases {
		if got := RewriteForDocker(in); got != want {
			t.Errorf("RewriteForDocker(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEnvVarsAndClearEnvVars(t *testing.T) {
	t.Cleanup(ResetGlobal)
	SetGlobal(Config{
		ProxyURL: "http://127.0.0.1:7890",
		NoProxy:  "searxng, 127.0.0.1, .internal",
	})

	localEnv := EnvVars("", "", false)
	wantLocal := []string{
		"HTTP_PROXY=http://127.0.0.1:7890",
		"HTTPS_PROXY=http://127.0.0.1:7890",
		"http_proxy=http://127.0.0.1:7890",
		"https_proxy=http://127.0.0.1:7890",
		"ALL_PROXY=http://127.0.0.1:7890",
		"all_proxy=http://127.0.0.1:7890",
		"NODE_USE_ENV_PROXY=1",
		"NO_PROXY=localhost,127.0.0.1,::1,searxng,.internal",
		"no_proxy=localhost,127.0.0.1,::1,searxng,.internal",
	}
	if !reflect.DeepEqual(localEnv, wantLocal) {
		t.Fatalf("local EnvVars = %#v, want %#v", localEnv, wantLocal)
	}

	dockerEnv := EnvVars("", "custom.local", true)
	if dockerEnv[0] != "HTTP_PROXY=http://host.docker.internal:7890" {
		t.Fatalf("docker EnvVars[0] = %q, want rewritten host.docker.internal", dockerEnv[0])
	}
	if dockerEnv[7] != "NO_PROXY=localhost,127.0.0.1,::1,custom.local,searxng,.internal" {
		t.Fatalf("docker NO_PROXY = %q", dockerEnv[7])
	}

	SetGlobal(Config{})
	if got := EnvVars("", "", false); got != nil {
		t.Fatalf("expected nil EnvVars when proxy unset, got %#v", got)
	}
	if cleared := ClearEnvVars(); len(cleared) == 0 || cleared[0] != "HTTP_PROXY=" {
		t.Fatalf("unexpected ClearEnvVars: %#v", cleared)
	}
}

func TestCheckConnectivity(t *testing.T) {
	origURL := checkURL
	t.Cleanup(func() { checkURL = origURL })

	if err := Check(context.Background(), Config{}); Reason(err) != "proxy_not_configured" {
		t.Fatalf("empty check reason = %q (%v)", Reason(err), err)
	}
	if err := Check(context.Background(), Config{ProxyURL: "ftp://bad"}); Reason(err) != "proxy_invalid" {
		t.Fatalf("invalid check reason = %q (%v)", Reason(err), err)
	}

	// Probe target URL (HTTP over HTTP proxy so httptest proxy receives plain request).
	checkURL = "http://probe.example.com/generate_204"

	// 1. Success via proxy returning 204.
	okProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer okProxy.Close()
	if err := Check(context.Background(), Config{ProxyURL: okProxy.URL}); err != nil {
		t.Fatalf("expected ok proxy check, got %v", err)
	}

	// 2. Proxy returning 407 maps to proxy_auth.
	authProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer authProxy.Close()
	if err := Check(context.Background(), Config{ProxyURL: authProxy.URL}); Reason(err) != "proxy_auth" {
		t.Fatalf("407 check reason = %q (%v)", Reason(err), err)
	}

	// 3. Closed local port maps to proxy_refused.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()
	if err := Check(context.Background(), Config{ProxyURL: "http://" + closedAddr}); Reason(err) != "proxy_refused" {
		t.Fatalf("closed port check reason = %q (%v)", Reason(err), err)
	}
}
