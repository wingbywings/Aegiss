package resource

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
)

type browserTransport func(*http.Request) (*http.Response, error)

func (f browserTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestPublicBrowserDestinations(t *testing.T) {
	for _, raw := range []string{"https://example.org", "https://www.example.org/a?q=1#section", "https://example.org/%E6%B5%8B%E8%AF%95"} {
		if !PublicBrowserURL(raw) {
			t.Errorf("rejected %s", raw)
		}
	}
	for _, raw := range []string{"https://127.0.0.1/", "https://[::1]/", "https://localhost/", "https://host.local/", "https://user@example.org/", "http://example.org/", "https://example.org:8080/", "file:///tmp/data", "https://example.org\\@localhost/", "https://169.254.169.254/", "https://example.org/a\nb"} {
		if PublicBrowserURL(raw) {
			t.Errorf("accepted %s", raw)
		}
	}
	b := OpenPublicBrowser(1)
	defer b.Close()
	dial := b.client.Transport.(*http.Transport).DialContext
	for _, dest := range []string{"127.0.0.1:443", "localhost:443", "example.org:80", "[::1]:443"} {
		if conn, err := dial(t.Context(), "tcp", dest); err == nil {
			conn.Close()
			t.Fatal("unrestricted dial", dest)
		}
	}
}

func TestBrowserReadOnlyRelay(t *testing.T) {
	b := OpenPublicBrowser(1)
	calls := 0
	b.client.Transport = browserTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != "GET" || req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" || req.Body != nil {
			t.Fatal("unexpected request")
		}
		h := http.Header{"Content-Type": {"application/json; charset=utf-8"}}
		status := 200
		switch req.URL.Path {
		case "/redirect":
			status = 302
			h.Set("Location", "https://example.org/a?page=1")
		case "/local":
			status = 302
			h.Set("Location", "https://127.0.0.1/")
		case "/download":
			h.Set("Content-Disposition", "attachment")
		}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader("{}")), Request: req}, nil
	})
	for _, bad := range [][2]string{{"https://localhost/", "document"}, {"https://example.org/", "download"}, {"https://example.org/", "websocket"}} {
		b.Fetch(t.Context(), bad[0], bad[1])
	}
	if calls != 0 {
		t.Fatal("denied request reached transport")
	}
	if got := b.Fetch(t.Context(), "https://example.org/redirect", "document"); got.Location != "https://example.org/a?page=1" || calls != 1 {
		t.Fatal("redirect not sent to isolated browser", got)
	}
	for _, path := range []string{"/local", "/download"} {
		if got := b.Fetch(t.Context(), "https://example.org"+path, "fetch"); got.Status != 0 {
			t.Fatal("unexpected allowed response", got)
		}
	}
	if got := b.Fetch(t.Context(), "https://example.org/data?q=1", "xhr"); string(got.Body) != "{}" {
		t.Fatal("expected dynamic JSON", got)
	}
}

func TestPublicBrowserUserAgentAndErrors(t *testing.T) {
	b := OpenPublicBrowser(1)
	defer b.Close()
	b.client.Transport = browserTransport(func(req *http.Request) (*http.Response, error) {
		ua := req.Header.Get("User-Agent")
		if ua == "" || strings.Contains(ua, "Go-http-client") {
			t.Fatalf("unexpected User-Agent: %q", ua)
		}
		switch req.URL.Path {
		case "/dns-blocked":
			return nil, errors.Join(ErrHTTPSource, ErrSyntheticDNS)
		case "/forbidden":
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Header:     http.Header{"Content-Type": {"text/html"}},
				Body:       io.NopCloser(strings.NewReader("forbidden")),
				Request:    req,
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/html; charset=utf-8"}},
				Body:       io.NopCloser(strings.NewReader("<html></html>")),
				Request:    req,
			}, nil
		}
	})
	if got := b.Fetch(t.Context(), "https://example.org/ok", "document"); got.Status != 200 || got.Error != "" {
		t.Fatalf("unexpected ok reply: %+v", got)
	}
	if got := b.Fetch(t.Context(), "https://example.org/dns-blocked", "document"); got.Status != 0 || got.Error != "synthetic_dns_blocked" {
		t.Fatalf("unexpected dns blocked reply: %+v", got)
	}
	if got := b.Fetch(t.Context(), "https://example.org/forbidden", "document"); got.Status != http.StatusForbidden || got.Error != "http_403" {
		t.Fatalf("unexpected forbidden reply: %+v", got)
	}
}

func TestPublicBrowserUsesGlobalProxyAndClassifiesRefused(t *testing.T) {
	t.Cleanup(egressproxy.ResetGlobal)

	var proxyCalls int
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalls++
		w.WriteHeader(http.StatusOK)
	}))
	defer proxy.Close()

	// Note: PublicBrowser only accepts https:// URLs; using CONNECT through httptest proxy
	// returns 200 tunnel established, then TLS fails unless the proxy tunnels TLS.
	// Using a closed proxy verifies that PublicBrowser attempted the proxy and returned proxy_refused.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	egressproxy.SetGlobal(egressproxy.Config{ProxyURL: "http://" + closedAddr})
	b := OpenPublicBrowser(1)
	defer b.Close()
	if got := b.Fetch(t.Context(), "https://example.org/page", "document"); got.Error != "proxy_refused" {
		t.Fatalf("expected proxy_refused on closed global proxy, got %+v", got)
	}

	// Verify active proxy receives CONNECT for https://example.org.
	egressproxy.SetGlobal(egressproxy.Config{ProxyURL: proxy.URL})
	b.Fetch(t.Context(), "https://example.org/page", "document")
	if proxyCalls == 0 {
		t.Fatal("expected PublicBrowser to dial via AEGISS_GLOBAL_PROXY")
	}
}
