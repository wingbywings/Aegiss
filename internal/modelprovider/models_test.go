package modelprovider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestListUpstreamModelsFormats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models" && r.Header.Get("Authorization") == "Bearer sk-openai":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"},{"id":"gpt-4o-mini"},{"id":"gpt-4o"}]}`))
		case r.URL.Path == "/v1/models" && r.Header.Get("x-api-key") == "sk-anth":
			if r.Header.Get("anthropic-version") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4"},{"id":"claude-3-7-sonnet"}]}`))
		case r.URL.Path == "/v1beta/models" && r.Header.Get("x-goog-api-key") == "sk-gem":
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-pro"},{"name":"models/gemini-2.5-flash"}]}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		}
	}))
	defer srv.Close()

	gotOpenAI, err := ListUpstreamModels(context.Background(), "openai", srv.URL+"/v1", "sk-openai", "")
	if err != nil {
		t.Fatalf("openai ListUpstreamModels failed: %v", err)
	}
	wantOpenAI := []string{"gpt-4o", "gpt-4o-mini"}
	if !reflect.DeepEqual(gotOpenAI, wantOpenAI) {
		t.Fatalf("openai models = %v, want %v", gotOpenAI, wantOpenAI)
	}

	gotAnthropic, err := ListUpstreamModels(context.Background(), "anthropic", srv.URL, "sk-anth", "")
	if err != nil {
		t.Fatalf("anthropic ListUpstreamModels failed: %v", err)
	}
	wantAnthropic := []string{"claude-3-7-sonnet", "claude-sonnet-4"}
	if !reflect.DeepEqual(gotAnthropic, wantAnthropic) {
		t.Fatalf("anthropic models = %v, want %v", gotAnthropic, wantAnthropic)
	}

	gotGemini, err := ListUpstreamModels(context.Background(), "gemini", srv.URL, "sk-gem", "")
	if err != nil {
		t.Fatalf("gemini ListUpstreamModels failed: %v", err)
	}
	wantGemini := []string{"gemini-2.5-flash", "gemini-2.5-pro"}
	if !reflect.DeepEqual(gotGemini, wantGemini) {
		t.Fatalf("gemini models = %v, want %v", gotGemini, wantGemini)
	}

	if _, err := ListUpstreamModels(context.Background(), "openai", srv.URL+"/v1", "bad-key", ""); err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("expected 401 error, got %v", err)
	}
}
