package execution

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/report"
	"github.com/wingbywings/Aegiss/internal/resource"
)

func TestBrowserActivityProjection(t *testing.T) {
	redact := func(s string) string { return strings.ReplaceAll(s, "vaultsecret", "[redacted]") }
	for _, tc := range []struct{ input, target string }{
		{`{"command":"goto","url":"https://example.org/tree/main/src-tauri?q=private#private"}`, "https://example.org/tree/main/src-tauri"},
		{`{"command":"open","url":"https://example.org/reset/private"}`, "https://example.org/…"},
		{`{"command":"goto","url":"https://example.org/%76aultsecret/private"}`, "https://example.org/…"},
		{`{"command":"goto","url":"https://name:private@example.org/x"}`, ""},
		{`{"command":"open"}`, ""},
		{`{"command":"fill","ref":"e2","value":"private"}`, "e2"},
		{`{"command":"select","ref":"f1e2","value":"private"}`, "f1e2"},
		{`{"command":"press","value":"PageDown"}`, "PageDown"},
		{`{"command":"click","ref":"e4"}`, "e4"},
	} {
		item := SummarizeTurn(`{"browser":`+tc.input+`}`, "", redact)
		raw, _ := json.Marshal(item)
		if item.Kind != "playwright_cli" || item.Target != tc.target || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "vaultsecret") {
			t.Fatal(string(raw))
		}
	}
}

func TestBrowserRetryBoundaries(t *testing.T) {
	for _, code := range []string{"scope_denied", "synthetic_dns_blocked", "invalid_frame", "invalid_result_url", "http_403", "redirect_limit", "tool_denied"} {
		if (browserMetrics{Code: code}).canRetry(browserCommand{Command: "goto", URL: "https://example.org/"}) {
			t.Fatal(code)
		}
	}
	metric := browserMetrics{Code: "request_limit"}
	for _, action := range []browserCommand{{Command: "click", Ref: "e1"}, {Command: "press", Value: "PageDown"}, {Command: "goto", URL: "https://127.0.0.1/"}} {
		if metric.canRetry(action) {
			t.Fatal(action)
		}
	}
	if !metric.canRetry(browserCommand{Command: "goto", URL: "https://example.org/"}) {
		t.Fatal("lost navigation recovery")
	}
	if got := browserNoticeWithErr(&browserObservation{Failed: true, Notice: "untrusted text"}, ""); got != "action_failed" {
		t.Fatal(got)
	}
}

func TestBrowserRelayDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		input, code string
		prior       int
	}{
		{`{"id":257}`, "request_limit", 256},
		{`{"id":9}`, "invalid_sequence", 0},
		{"non-json", "invalid_frame", 0},
		{"", "stream_closed", 0},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		c := &cliSession{ctx: ctx, cancel: cancel, requests: tc.prior, out: bufio.NewScanner(strings.NewReader(tc.input)), in: json.NewEncoder(io.Discard)}
		c.startPublicRelay(1)
		<-c.public.result
		_, err := c.publicAction(browserCommand{Command: "open", URL: "https://example.org"})
		m := c.metrics(time.Now(), nil, err)
		if !errors.Is(err, ErrBrowserSnapshot) || m.Code != tc.code {
			t.Fatalf("%+v %v", m, err)
		}
		cancel()
	}
}

func TestBrowserSharedExcerpts(t *testing.T) {
	const link = "https://example.org"
	rc := &researchContext{Pages: []report.Page{{Source: report.Source{URL: link}, Passages: []string{"public text"}}}}
	owners := &pageOwners{assigned: map[string]int64{}}
	owners.reserve("browse "+link, 166)
	owners.reserve("context "+link, 167)
	if !owners.reuse(rc, link+"/", 167) || owners.reuse(rc, link, 166) || owners.reuse(rc, link+"/next", 167) || owners.reuse(nil, link, 167) {
		t.Fatal("incorrect excerpt ownership")
	}
	owners = &pageOwners{assigned: map[string]int64{}}
	var opened atomic.Int32
	var group sync.WaitGroup
	for i := int64(1); i <= 12; i++ {
		group.Go(func() {
			if !owners.reuse(rc, link, i) {
				opened.Add(1)
			}
		})
	}
	group.Wait()
	if opened.Load() != 1 {
		t.Fatal(opened.Load())
	}
}

func TestBrowserFixedLimits(t *testing.T) {
	site, err := resource.OpenBrowserSite(1, "https://test.invalid/start", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	c := &cliSession{ctx: t.Context(), site: site, in: json.NewEncoder(io.Discard), out: bufio.NewScanner(strings.NewReader(`{"kind":"document","url":"https://test.invalid/start"}`))}
	_, err = c.act(browserCommand{Command: "open"})
	m := c.metrics(time.Now(), nil, err)
	if m.Code != "byte_limit" || m.Requests != 1 {
		t.Fatal(m)
	}
}
