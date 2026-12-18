package webfetch

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
	actool "github.com/Autumn-27/norma/tool"
)

func callFetch(t *testing.T, tool actool.CoreTool, target string, extract bool) actool.Result {
	t.Helper()
	input, err := json.Marshal(map[string]any{"url": target, "extract": extract})
	if err != nil {
		t.Fatal(err)
	}
	result, err := tool.Call(context.Background(), input, nil)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestIdentityAcrossRoutes(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")
	for _, ua := range []string{"", "Captured-UA/1.0"} {
		for _, route := range []string{"direct", "proxy", "fallback"} {
			t.Run(route+"/"+ua, func(t *testing.T) {
				t.Setenv("AEGISS_HTTP_USER_AGENT", ua)
				var targetCalls, proxyCalls atomic.Int32
				var mu sync.Mutex
				var selected string
				checkUA := func(r *http.Request) {
					mu.Lock()
					defer mu.Unlock()
					got := r.UserAgent()
					if ua == "" && !strings.HasPrefix(got, "Mozilla/5.0 ") {
						t.Errorf("random UA missing: %q", got)
					} else if ua != "" && got != ua {
						t.Errorf("User-Agent = %q, want %q", got, ua)
					}
					if selected != "" && selected != got {
						t.Errorf("redirect/retry UA changed from %q to %q", selected, got)
					}
					selected = got
				}
				target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					targetCalls.Add(1)
					checkUA(r)
					if r.URL.Path == "/start" {
						http.Redirect(w, r, "/page", http.StatusFound)
						return
					}
					w.Header().Set("Content-Type", "text/html")
					fmt.Fprint(w, `<h1>Page</h1><!--keep--><script src="/app.js"></script><form action="/submit"><input name="csrf" type="hidden" value="token"></form>`)
				}))
				defer target.Close()
				proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					proxyCalls.Add(1)
					checkUA(r)
					if route == "fallback" {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						conn.Close() // Deterministic EOF, causing the SDK-compatible retry.
						return
					}
					req := r.Clone(r.Context())
					req.RequestURI = ""
					// A forwarding proxy must preserve absence, like Aegiss's sink.
					if _, present := req.Header["User-Agent"]; !present {
						req.Header.Set("User-Agent", "")
					}
					resp, err := target.Client().Do(req)
					if err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					defer resp.Body.Close()
					for key, values := range resp.Header {
						w.Header()[key] = values
					}
					w.WriteHeader(resp.StatusCode)
					io.Copy(w, resp.Body)
				}))
				defer proxy.Close()
				cfg := actool.WebFetchConfig{}
				if route != "direct" {
					cfg.Proxy = proxy.URL
				}
				result := callFetch(t, New(cfg), target.URL+"/start", true)
				for _, want := range []string{"[200 OK]", "# Page", "=== RECON ===", "keep", "/app.js", "csrf(hidden=token)"} {
					if result.IsError || !strings.Contains(result.Flatten(), want) {
						t.Fatalf("missing %q in result: %+v", want, result)
					}
				}
				if targetCalls.Load() != 2 {
					t.Errorf("target calls = %d, want 2", targetCalls.Load())
				}
				if route != "direct" && proxyCalls.Load() == 0 {
					t.Error("configured proxy was bypassed")
				}
			})
		}
	}
}

func TestTLSAndStaticAssetGuard(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")
	t.Setenv("AEGISS_HTTP_USER_AGENT", "Captured-UA/1.0")
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.UserAgent() != "Captured-UA/1.0" {
			t.Errorf("User-Agent = %q", r.UserAgent())
		}
		fmt.Fprint(w, "verified")
	}))
	defer server.Close()
	certPath := filepath.Join(t.TempDir(), "ca.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(certPath, cert, 0600); err != nil {
		t.Fatal(err)
	}
	tool := New(actool.WebFetchConfig{CACert: certPath})
	if result := callFetch(t, tool, server.URL, false); result.IsError || !strings.Contains(result.Flatten(), "verified") {
		t.Fatalf("CA trust lost: %+v", result)
	}
	if result := callFetch(t, tool, server.URL+"/app.js?v=1", false); !result.IsError {
		t.Fatalf("static asset guard lost: %+v", result)
	}
	if calls.Load() != 1 {
		t.Errorf("static asset triggered network request: calls = %d", calls.Load())
	}
}

func TestIdentitySelectedForEachCall(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")
	t.Setenv("AEGISS_HTTP_USER_AGENT", "Before-Tool-Creation")
	tool := New(actool.WebFetchConfig{})
	seen := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.UserAgent()
		fmt.Fprint(w, "ok")
	}))
	defer server.Close()
	for _, want := range []string{"First-Call", "Second-Call"} {
		t.Setenv("AEGISS_HTTP_USER_AGENT", want)
		if result := callFetch(t, tool, server.URL, false); result.IsError {
			t.Fatal(result.Flatten())
		}
		if got := <-seen; got != want {
			t.Fatalf("identity cached across calls: got %q, want %q", got, want)
		}
	}
}

func TestSDKMetadataPreserved(t *testing.T) {
	base := actool.NewWebFetch(actool.WebFetchConfig{})
	local := New(actool.WebFetchConfig{})
	if local.Name() != base.Name() || local.Description() != base.Description() || !reflect.DeepEqual(local.InputSchema(), base.InputSchema()) {
		t.Fatal("SDK tool contract changed")
	}
}

func TestIsPublicIP(t *testing.T) {
	cases := []struct {
		ip     string
		public bool
	}{
		{"1.1.1.1", true},
		{"93.184.216.34", true},
		{"2606:2800:220:1:248:1893:25c8:1946", true},
		{"127.0.0.1", false},
		{"::1", false},
		{"::ffff:127.0.0.1", false},
		{"169.254.169.254", false},
		{"10.0.0.1", false},
		{"172.16.0.1", false},
		{"192.168.1.1", false},
		{"100.64.0.2", false},
		{"198.18.0.1", false},
		{"0.0.0.0", false},
		{"fd00::1", false},
		{"fe80::1", false},
		{"2001:db8::1", false},
	}
	for _, tc := range cases {
		addr := netip.MustParseAddr(tc.ip)
		if got := isPublicIP(addr); got != tc.public {
			t.Errorf("isPublicIP(%s) = %v, want %v", tc.ip, got, tc.public)
		}
	}
}

func TestSSRFBlocksPrivateAndLoopback(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "")
	tool := New(actool.WebFetchConfig{})
	targets := []string{
		"http://127.0.0.1:8585/",
		"http://[::1]:8585/",
		"http://localhost:8585/api/health",
		"http://LOCALHOST./",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/",
		"http://192.168.1.1/",
		"http://[::ffff:127.0.0.1]/",
		"http://metadata.google.internal/",
		"http://printer.local/",
		"http://user:pass@example.com/",
		"file:///etc/passwd",
	}
	for _, target := range targets {
		res := callFetch(t, tool, target, false)
		if !res.IsError {
			t.Errorf("expected SSRF block for %q, got success: %s", target, res.Flatten())
		}
	}
}

func TestSSRFBlocksRedirect(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "")
	client := newFetchClient(actool.WebFetchConfig{})
	if client.CheckRedirect == nil {
		t.Fatal("expected CheckRedirect to be configured")
	}
	prior, _ := http.NewRequest(http.MethodGet, "https://example.com/", nil)
	for _, target := range []string{
		"http://127.0.0.1/",
		"http://169.254.169.254/latest/meta-data/",
		"https://localhost/admin",
		"https://example.com/bundle.js",
	} {
		next, err := http.NewRequest(http.MethodGet, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := client.CheckRedirect(next, []*http.Request{prior}); err == nil {
			t.Errorf("expected CheckRedirect to reject %q", target)
		}
	}
}

func TestProxyLikelyErrIgnoresSSRFBlock(t *testing.T) {
	wrapped := fmt.Errorf("request blocked: %w", ErrBlockedPrivateAddress)
	if proxyLikelyErr(wrapped) {
		t.Fatal("proxyLikelyErr should never retry on ErrBlockedPrivateAddress")
	}
}

func TestEnvProxyResolution(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")
	var proxyCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "via-env-proxy")
	}))
	defer target.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalls.Add(1)
		req := r.Clone(r.Context())
		req.RequestURI = ""
		resp, err := target.Client().Do(req)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	defer proxy.Close()

	t.Setenv("AEGISS_WEBFETCH_PROXY", proxy.URL)
	res := callFetch(t, New(actool.WebFetchConfig{}), target.URL, false)
	if res.IsError || !strings.Contains(res.Flatten(), "via-env-proxy") || proxyCalls.Load() == 0 {
		t.Fatalf("expected AEGISS_WEBFETCH_PROXY to route request, got res=%+v calls=%d", res, proxyCalls.Load())
	}
}

func TestSyntheticDNSFallback(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "")
	origLookup := lookupHostIPs
	origDoH := resolveSyntheticPublicIPs
	origDial := dialAddress
	t.Cleanup(func() {
		lookupHostIPs = origLookup
		resolveSyntheticPublicIPs = origDoH
		dialAddress = origDial
	})

	lookupHostIPs = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("198.18.228.19")}, nil
	}

	// 1. Without AEGISS_PUBLIC_DNS_FALLBACK=google, synthetic DNS returns ErrSyntheticDNS.
	t.Setenv("AEGISS_PUBLIC_DNS_FALLBACK", "")
	if _, err := dialPublicContext(context.Background(), "tcp", "html.duckduckgo.com:443"); !errors.Is(err, ErrSyntheticDNS) {
		t.Fatalf("expected ErrSyntheticDNS without fallback, got %v", err)
	}

	// 2. With fallback=google, private DoH answers are still blocked by SSRF protection.
	t.Setenv("AEGISS_PUBLIC_DNS_FALLBACK", "google")
	resolveSyntheticPublicIPs = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("10.0.0.5")}, nil
	}
	if _, err := dialPublicContext(context.Background(), "tcp", "evil.example:443"); !errors.Is(err, ErrBlockedPrivateAddress) {
		t.Fatalf("expected ErrBlockedPrivateAddress when DoH returns private IPs, got %v", err)
	}

	// 3. With fallback=google and verified public IP, dialing falls back to synthetic IP if real IP fails.
	resolveSyntheticPublicIPs = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("52.142.124.215")}, nil
	}
	var dialed []string
	dialAddress = func(_ context.Context, _ string, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		if addr == "52.142.124.215:443" {
			return nil, errors.New("tun requires synthetic ip")
		}
		c1, c2 := net.Pipe()
		_ = c2.Close()
		return c1, nil
	}
	conn, err := dialPublicContext(context.Background(), "tcp", "html.duckduckgo.com:443")
	if err != nil {
		t.Fatalf("expected synthetic fallback dial to succeed, got %v", err)
	}
	_ = conn.Close()
	if len(dialed) != 2 || dialed[0] != "52.142.124.215:443" || dialed[1] != "198.18.228.19:443" {
		t.Fatalf("unexpected dial sequence: %v", dialed)
	}
}

func TestGlobalProxyBypassesSyntheticDNSAndHonorsPrecedence(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "")
	t.Setenv("AEGISS_PUBLIC_DNS_FALLBACK", "")
	t.Setenv("AEGISS_WEBFETCH_PROXY", "")
	t.Cleanup(egressproxy.ResetGlobal)

	var globalCalls, specificCalls atomic.Int32
	globalProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		globalCalls.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "via-global-proxy")
	}))
	defer globalProxy.Close()
	specificProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		specificCalls.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "via-specific-proxy")
	}))
	defer specificProxy.Close()

	// 1. Global proxy routes public URL even when local DNS returns Fake-IP 198.18.0.0/15.
	egressproxy.SetGlobal(egressproxy.Config{ProxyURL: globalProxy.URL})
	res := callFetch(t, New(actool.WebFetchConfig{}), "http://93.184.216.34/docs", false)
	if res.IsError || !strings.Contains(res.Flatten(), "via-global-proxy") || globalCalls.Load() != 1 {
		t.Fatalf("expected global proxy to serve request, got res=%+v calls=%d", res, globalCalls.Load())
	}

	// 2. AEGISS_WEBFETCH_PROXY overrides AEGISS_GLOBAL_PROXY.
	t.Setenv("AEGISS_WEBFETCH_PROXY", specificProxy.URL)
	res = callFetch(t, New(actool.WebFetchConfig{}), "http://93.184.216.34/docs", false)
	if res.IsError || !strings.Contains(res.Flatten(), "via-specific-proxy") || specificCalls.Load() != 1 {
		t.Fatalf("expected AEGISS_WEBFETCH_PROXY to override global proxy, got res=%+v calls=%d", res, specificCalls.Load())
	}

	// 3. Closed global proxy does not fall back to direct or report ErrSyntheticDNS.
	t.Setenv("AEGISS_WEBFETCH_PROXY", "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()
	egressproxy.SetGlobal(egressproxy.Config{ProxyURL: "http://" + closedAddr})
	res = callFetch(t, New(actool.WebFetchConfig{}), "http://93.184.216.34/docs", false)
	if !res.IsError || strings.Contains(res.Flatten(), "synthetic DNS") || !strings.Contains(res.Flatten(), "connection refused") {
		t.Fatalf("expected proxy connection refused without synthetic DNS fallback, got %+v", res)
	}
}
