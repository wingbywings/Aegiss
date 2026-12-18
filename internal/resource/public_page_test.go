package resource

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
)

func TestPublicPageDestination(t *testing.T) {
	for _, addr := range []string{"https://orca.dev", "https://www.example.org/a.html", "https://example.co.uk/News"} {
		if _, err := PublicPageURL(addr); err != nil {
			t.Error(addr, err)
		}
	}
	for _, addr := range []string{"https://localhost", "https://host.local", "https://127.0.0.1/", "http://example.org", "https://example.org:443", "https://[::1]/", "https://user@example.com", "https://example.com/?key=abc", "https://example.com#secret", "https://foo..org", "https://169.254.169.254", "https://127.1"} {
		if _, err := PublicPageURL(addr); err == nil {
			t.Errorf("accepted %s", addr)
		}
	}
	for _, raw := range []string{"::1", "::ffff:127.0.0.1", "169.254.169.254", "192.168.1.1", "198.18.223.180", "100.64.0.2", "10.0.0.1", "0.0.0.0", "2001:db8::1", "64:ff9b::a00:1", "fd00::1", "fe80::1", "224.0.0.1"} {
		if publicPageIP(netip.MustParseAddr(raw)) {
			t.Error(raw)
		}
	}
	for _, raw := range []string{"104.21.21.240", "2606:4700:4700::1111"} {
		if !publicPageIP(netip.MustParseAddr(raw)) {
			t.Error(raw)
		}
	}
}

func TestOpenPublicPageConfiguresGlobalProxy(t *testing.T) {
	t.Cleanup(egressproxy.ResetGlobal)
	var called bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()

	egressproxy.SetGlobal(egressproxy.Config{ProxyURL: proxy.URL})
	src, err := OpenPublicPage(1, "https://example.org/docs")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	_, _ = src.Read(t.Context(), 1024)
	if !called {
		t.Fatal("expected OpenPublicPage to route through AEGISS_GLOBAL_PROXY")
	}
}
