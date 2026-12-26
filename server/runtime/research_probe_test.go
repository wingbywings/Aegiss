package runtimeapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestProbeResearchSources(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html><title>Docs</title></html>"))
		case "/vercel429":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("Vercel Security Checkpoint"))
		case "/cf403":
			w.Header().Set("cf-mitigated", "challenge")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<html><title>Just a moment...</title></html>"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	oldClient, oldSkip := probeHTTPClient, probeSkipSSRFCheck
	probeHTTPClient = srv.Client()
	probeSkipSSRFCheck = true
	defer func() {
		probeHTTPClient = oldClient
		probeSkipSSRFCheck = oldSkip
	}()

	results := probeResearchSources(context.Background(), []db.ResearchSourceRef{
		{ID: "s1", URL: srv.URL + "/ok", Kind: db.ResearchSourceKindWebpage, Required: true},
		{ID: "s2", URL: srv.URL + "/vercel429", Kind: db.ResearchSourceKindWebpage, Required: true},
		{ID: "s3", URL: srv.URL + "/cf403", Kind: db.ResearchSourceKindWebpage, Required: true},
		{ID: "s4", Tool: "kalshi_market", Kind: db.ResearchSourceKindTool, Required: true},
	})
	if len(results) != 3 {
		t.Fatalf("expected 3 webpage probe results, got %d: %+v", len(results), results)
	}
	if !results[0].OK || results[0].HTTPStatus != 200 || results[0].Blocked {
		t.Fatalf("expected s1 OK, got %+v", results[0])
	}
	if results[1].OK || !results[1].Blocked || results[1].HTTPStatus != 429 || !strings.Contains(results[1].Warning, "WAF") {
		t.Fatalf("expected s2 blocked 429 warning, got %+v", results[1])
	}
	if results[2].OK || !results[2].Blocked || results[2].HTTPStatus != 403 {
		t.Fatalf("expected s3 blocked 403, got %+v", results[2])
	}
}
