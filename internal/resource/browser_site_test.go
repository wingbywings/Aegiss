package resource

import (
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestBrowserSiteOnlyReadsDeclaredPaths(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("browser relay sent a restricted method or header")
		}
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<p>test</p>"))
		case "/redirect":
			http.Redirect(w, r, "/not-declared", http.StatusFound)
		default:
			t.Error("relay fetched an unlisted path")
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	site, err := OpenBrowserSite(1, server.URL+"/", []string{"/redirect"}, roots)
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	for _, url := range []string{server.URL + "/not-declared", server.URL + "/?secret=1",
		server.URL + "/a/../", server.URL + "/#fragment", "https://other.invalid/"} {
		if _, _, err := site.Fetch(t.Context(), url, "document", 100); !errors.Is(err, ErrBrowserSite) {
			t.Fatal("scope validation failed", err)
		}
	}
	if requests.Load() != 0 {
		t.Fatal("invalid request reached the server")
	}
	if out, media, err := site.Fetch(t.Context(), site.Start, "document", 100); err != nil || media != "text/html" || string(out) != "<p>test</p>" {
		t.Fatalf("declared document: %q %q %v", out, media, err)
	}
	if _, _, err := site.Fetch(t.Context(), server.URL+"/redirect", "document", 100); !errors.Is(err, ErrBrowserSite) {
		t.Fatal("relay followed a redirect", err)
	}
	if _, _, err := site.Fetch(t.Context(), site.Start, "document", 1); !errors.Is(err, ErrHTTPResourceLimit) {
		t.Fatal("oversized page accepted", err)
	}
	if requests.Load() != 3 {
		t.Fatalf("resource requests: %d", requests.Load())
	}
}
