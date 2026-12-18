package modelprovider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	"github.com/wingbywings/Aegiss/llmrec"
)

func TestRequestLimiter(t *testing.T) {
	var l RequestLimiter
	if err := l.Configure(2, 0); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	start := time.Now()
	for range 3 {
		if err := l.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 400*time.Millisecond {
		t.Fatalf("expected rate-limit delay for 3rd attempt at 2/s, got %v", elapsed)
	}
}

func TestIsQuotaExhaustedMessage(t *testing.T) {
	if !IsQuotaExhaustedMessage(`{"error":"insufficient_quota: credit balance exhausted"}`) {
		t.Fatal("expected quota exhaustion match")
	}
	if IsQuotaExhaustedMessage(`status 429: too many requests (RPM rate limit exceeded)`) {
		t.Fatal("rate limit should remain transient 429")
	}
	if IsQuotaExhaustedMessage(`status 401: invalid key insufficient_quota`) {
		t.Fatal("401 should not normalize to quota exhaustion")
	}
}

func TestQuotaAwareTransportAndStreamingProvider(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if got := r.Header.Get("X-Session-ID"); got != "sess-stage1" {
			t.Errorf("X-Session-ID = %q, want sess-stage1", got)
		}
		if calls == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"You exceeded your current quota"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"OK\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	cfg := ConfigFrom("openai", "gpt-4o", srv.URL, "sk-test-secret", "")
	cfg.SessionHeaderKey = "X-Session-ID"
	cfg.SingleAttempt = true

	prov, err := cfg.NewProvider()
	if err != nil {
		t.Fatal(err)
	}
	ctx, capt := llmrec.NewCapture(transcript.WithSessionID(context.Background(), "sess-stage1"))
	req := llm.CompletionRequest{Messages: []llm.Message{llm.UserText("hi")}}

	for _, err := range prov.Stream(ctx, req) {
		if err == nil {
			t.Fatal("expected 402 quota exhaustion error on first attempt")
		}
		if !strings.Contains(err.Error(), "402") {
			t.Fatalf("expected normalized 402 error, got %v", err)
		}
		break
	}
	var got string
	for ev, err := range prov.Stream(ctx, req) {
		if err != nil {
			t.Fatalf("second stream failed: %v", err)
		}
		if ev.Type == llm.SETextDelta {
			got += ev.Text
		}
	}
	if got != "OK" {
		t.Fatalf("stream text = %q, want OK", got)
	}
	if capt.RawRequest() == "" || !strings.Contains(capt.RawResponse(), "HTTP 429") || !strings.Contains(capt.RawResponse(), "\"OK\"") {
		t.Fatalf("unexpected raw capture: req=%q resp=%q", capt.RawRequest(), capt.RawResponse())
	}
}

// Run the actual SDK with a local transport and virtual time. A change in
// Norma's built-in backoff must not silently diverge from the read-only page.
type policyTransport func(*http.Request) (*http.Response, error)

func (f policyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestModelPoolRetrySchedule(t *testing.T) {
	for _, tc := range []struct {
		name            string
		status, retries int
	}{{"connect", 503, 3}, {"empty", 200, 2}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				last, calls := time.Now(), 0
				client := &http.Client{Transport: policyTransport(func(r *http.Request) (*http.Response, error) {
					defer r.Body.Close()
					if calls > 0 && time.Since(last) != RetryDelay(calls-1) {
						t.Fatalf("retry %d after %v", calls, time.Since(last))
					}
					last = time.Now()
					calls++
					return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"stop"}]}`))}, nil
				})}
				cfg := ConfigFrom("openai", "test", "https://example.invalid/v1", "test", "")
				provider, err := cfg.newProvider(client, nil)
				if err != nil {
					t.Fatal(err)
				}
				_, _, _, err = provider.Complete(t.Context(), llm.CompletionRequest{Messages: []llm.Message{llm.UserText("test")}})
				if calls != tc.retries+1 || (err != nil) != (tc.status != 200) {
					t.Fatalf("calls %d, error %v", calls, err)
				}
			})
		})
	}
}
