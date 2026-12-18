package websearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/webfetch"
)

func TestConfigFromLookupAndAutoPriority(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "")

	env := map[string]string{
		"AEGISS_WEBSEARCH_TAVILY_API_KEY":     "tvly-1",
		"AEGISS_WEBSEARCH_TAVILY_BASE_URL":    "https://tavily.example.com",
		"AEGISS_WEBSEARCH_BRAVE_API_KEY":      "brave-1",
		"AEGISS_WEBSEARCH_SERPER_API_KEY":     "serper-1",
		"AEGISS_WEBSEARCH_SEARXNG_BASE_URL":   "http://searx.local:8080",
		"AEGISS_WEBSEARCH_SEARXNG_ALLOW_HTTP": "1",
	}
	cfg := ConfigFromLookup(func(k string) string { return env[k] })
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !c.Enabled() || c.ProviderName() != "tavily" {
		t.Fatalf("expected auto priority to pick tavily, got %q", c.ProviderName())
	}
	for _, p := range []string{"tavily", "brave", "serper", "searxng", "duckduckgo"} {
		if !c.ProviderConfigured(p) {
			t.Errorf("expected %s to be configured", p)
		}
	}

	// Removing tavily falls back to brave; removing brave falls back to serper;
	// removing serper falls back to searxng; removing searxng falls back to duckduckgo.
	cfg.Tavily = ProviderConfig{}
	if c, err = NewClient(cfg); err != nil || c.ProviderName() != "brave" {
		t.Fatalf("expected brave, got (%v, %v)", c, err)
	}
	cfg.Brave = ProviderConfig{}
	if c, err = NewClient(cfg); err != nil || c.ProviderName() != "serper" {
		t.Fatalf("expected serper, got (%v, %v)", c, err)
	}
	cfg.Serper = ProviderConfig{}
	if c, err = NewClient(cfg); err != nil || c.ProviderName() != "searxng" {
		t.Fatalf("expected searxng, got (%v, %v)", c, err)
	}
	cfg.SearXNG = ProviderConfig{}
	if c, err = NewClient(cfg); err != nil || c.ProviderName() != "duckduckgo" {
		t.Fatalf("expected duckduckgo zero-config fallback, got (%v, %v)", c, err)
	}

	// Explicit selection while other providers remain independently configured.
	cfgAll := ConfigFromLookup(func(k string) string { return env[k] })
	cfgAll.Provider = "searxng"
	c, err = NewClient(cfgAll)
	if err != nil || c.ProviderName() != "searxng" || !c.ProviderConfigured("tavily") {
		t.Fatalf("expected searxng active while tavily stays configured, got (%v, %v)", c, err)
	}

	// Explicit keyless duckduckgo works without any config.
	c, err = NewClient(Config{Provider: "duckduckgo"})
	if err != nil || !c.Enabled() || c.ProviderName() != "duckduckgo" {
		t.Fatalf("expected duckduckgo to work with zero config, got (%+v, %v)", c, err)
	}
}

func TestValidationAndPartialProviderErrors(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "")

	c, err := NewClient(Config{Provider: "disabled"})
	if err != nil || c.Enabled() {
		t.Fatalf("disabled config failed: c=%+v err=%v", c, err)
	}

	if _, err := NewClient(Config{Provider: "tavily"}); !errors.Is(err, ErrConfig) {
		t.Fatalf("tavily without api key should fail with ErrConfig, got %v", err)
	}

	if _, err := NewClient(Config{
		Provider: "searxng",
		SearXNG:  ProviderConfig{BaseURL: "http://searx.local:8080"},
	}); !errors.Is(err, ErrHTTPBlocked) {
		t.Fatalf("searxng plain HTTP without AllowHTTP should fail with ErrHTTPBlocked, got %v", err)
	}

	// Invalid SearXNG config does not break auto-selection of DuckDuckGo,
	// while surfacing its own error in ProviderErrors.
	c, err = NewClient(Config{
		SearXNG: ProviderConfig{BaseURL: "http://searx.local:8080"},
	})
	if err != nil || c.ProviderName() != "duckduckgo" {
		t.Fatalf("expected fallback to duckduckgo, got (%+v, %v)", c, err)
	}
	if !errors.Is(c.ProviderErrors()["searxng"], ErrHTTPBlocked) {
		t.Fatalf("expected searxng error recorded, got %+v", c.ProviderErrors())
	}

	c, err = NewClient(Config{
		Provider: "searxng",
		SearXNG:  ProviderConfig{BaseURL: "http://127.0.0.1:8080", AllowHTTP: true},
	})
	if err != nil || !c.Enabled() {
		t.Fatalf("searxng with AllowHTTP=true should succeed, got (%+v, %v)", c, err)
	}
}

func TestTavilySearch(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/search" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["api_key"] != "tvly-key" || body["query"] != "aegiss" || int(body["max_results"].(float64)) != 2 {
			t.Fatalf("unexpected payload: %+v", body)
		}
		if body["time_range"] != "week" {
			t.Fatalf("missing time_range: %+v", body)
		}
		fmt.Fprint(w, `{"results":[{"title":"Aegiss Docs","url":"https://example.com/docs","content":"Runtime guide","published_date":"2026-12-01"}]}`)
	}))
	defer srv.Close()

	c, err := NewClient(Config{
		Provider: "tavily",
		Tavily:   ProviderConfig{APIKey: "tvly-key", BaseURL: srv.URL, AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Search(context.Background(), Query{Query: "aegiss", Limit: 2, Site: "example.com", TimeRange: "week"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Title != "Aegiss Docs" || res[0].URL != "https://example.com/docs" || res[0].Date != "2026-12-01" {
		t.Fatalf("unexpected results: %+v", res)
	}
}

func TestPerProviderIndependentSearchWithProvider(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")

	braveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Subscription-Token") != "brave-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("freshness") != "pw" || !strings.Contains(r.URL.Query().Get("q"), "site:go.dev") {
			t.Fatalf("unexpected brave query: %s", r.URL.RawQuery)
		}
		fmt.Fprint(w, `{"web":{"results":[{"title":"Go","url":"https://go.dev","description":"Go language","age":"2 days ago"}]}}`)
	}))
	defer braveSrv.Close()

	serperSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "serper-key" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprint(w, `{"organic":[{"title":"Serper Hit","link":"https://example.org/a","snippet":"Found it","date":"Dec 1"}]}`)
	}))
	defer serperSrv.Close()

	searxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" || r.URL.Query().Get("format") != "json" {
			t.Fatalf("unexpected searxng request: %s", r.URL.String())
		}
		fmt.Fprint(w, `{"results":[{"title":"SearX","url":"https://docs.example.net","content":"Self hosted"}]}`)
	}))
	defer searxSrv.Close()

	c, err := NewClient(Config{
		Provider: "brave",
		Brave:    ProviderConfig{APIKey: "brave-key", BaseURL: braveSrv.URL, AllowHTTP: true},
		Serper:   ProviderConfig{APIKey: "serper-key", BaseURL: serperSrv.URL, AllowHTTP: true},
		SearXNG:  ProviderConfig{BaseURL: searxSrv.URL, AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	bres, err := c.Search(context.Background(), Query{Query: "slices", Site: "https://go.dev/doc", TimeRange: "week"})
	if err != nil || len(bres) != 1 || bres[0].URL != "https://go.dev" {
		t.Fatalf("brave default failed: res=%+v err=%v", bres, err)
	}
	sres, err := c.SearchWithProvider(context.Background(), "serper", Query{Query: "test"})
	if err != nil || len(sres) != 1 || sres[0].URL != "https://example.org/a" {
		t.Fatalf("serper explicit test failed: res=%+v err=%v", sres, err)
	}
	xres, err := c.SearchWithProvider(context.Background(), "searxng", Query{Query: "self hosted"})
	if err != nil || len(xres) != 1 || xres[0].Title != "SearX" {
		t.Fatalf("searxng explicit test failed: res=%+v err=%v", xres, err)
	}
}

func TestDuckDuckGoHTMLAndChallengeHandling(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")
	ddgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		if strings.Contains(q, "challenge") {
			fmt.Fprint(w, `<html><body><script src="/anomaly.js"></script>Unfortunately, bots use DuckDuckGo too.</body></html>`)
			return
		}
		if strings.Contains(q, "ratelimit") {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `<html><body>
			<div class="result result--ad"><a class="result__a" href="https://ad.example">Ad</a></div>
			<div class="result results_links">
				<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fguide">Guide Title</a>
				<a class="result__snippet">Useful snippet text</a>
			</div>
			<div class="result results_links">
				<a class="result__a" href="https://example.org/direct">Direct Link</a>
				<span class="result__snippet">Second snippet</span>
			</div>
		</body></html>`)
	}))
	defer ddgSrv.Close()

	c, err := NewClient(Config{
		Provider:   "duckduckgo",
		DuckDuckGo: ProviderConfig{BaseURL: ddgSrv.URL, AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Search(context.Background(), Query{Query: "golang", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].URL != "https://example.com/guide" || res[0].Title != "Guide Title" || res[1].URL != "https://example.org/direct" {
		t.Fatalf("unexpected ddg results: %+v", res)
	}

	if _, err := c.Search(context.Background(), Query{Query: "challenge"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on challenge page, got %v", err)
	}
	if _, err := c.Search(context.Background(), Query{Query: "ratelimit"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on HTTP 429, got %v", err)
	}
}

func TestToolCallFormattingAndDisabled(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"results":[{"title":"Result 1","url":"https://example.com/1","content":"Summary 1"}]}`)
	}))
	defer srv.Close()

	c, err := NewClient(Config{
		Provider: "tavily",
		Tavily:   ProviderConfig{APIKey: "k", BaseURL: srv.URL, AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	tool := New(c)
	out, err := tool.Call(context.Background(), []byte(`{"query":"hello","limit":3}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.IsError || !strings.Contains(out.Flatten(), "https://example.com/1") || !strings.Contains(out.Flatten(), "WebFetch") {
		t.Fatalf("unexpected tool output: %+v", out)
	}

	disabled := New(nil)
	dOut, err := disabled.Call(context.Background(), []byte(`{"query":"hello"}`), nil)
	if err != nil || !dOut.IsError {
		t.Fatalf("expected error from disabled tool, got %+v err=%v", dOut, err)
	}
}

func TestLoopbackEnvProxyWorksWithoutPrivateTargetBypass(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "")
	var proxyCalled bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalled = true
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[{"title":"Proxied","url":"https://example.com/ok","content":"Via proxy"}]}`)
	}))
	defer proxy.Close()

	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")

	c, err := NewClient(Config{
		Provider: "tavily",
		Tavily:   ProviderConfig{APIKey: "k", BaseURL: "http://93.184.216.34/search", AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Search(context.Background(), Query{Query: "hello"})
	if err != nil {
		t.Fatalf("expected loopback proxy to work with public target, got err=%v", err)
	}
	if !proxyCalled || len(res) != 1 || res[0].Title != "Proxied" {
		t.Fatalf("unexpected proxied result: called=%v res=%+v", proxyCalled, res)
	}
}

func TestSyntheticDNSReasonMapping(t *testing.T) {
	err := fmt.Errorf("dial failed: %w", webfetch.ErrSyntheticDNS)
	if got := Reason(err); got != "websearch_synthetic_dns" {
		t.Fatalf("Reason(ErrSyntheticDNS) = %q, want websearch_synthetic_dns", got)
	}
}

func TestProxyAndTimeoutReasonMapping(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{ErrProxyRefused, "websearch_proxy_refused"},
		{ErrProxyNetwork, "websearch_proxy_network"},
		{ErrTimeout, "websearch_timeout"},
	}
	for _, tc := range cases {
		if got := Reason(tc.err); got != tc.want {
			t.Fatalf("Reason(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestClosedLocalProxyReturnsProxyRefused(t *testing.T) {
	t.Cleanup(egressproxy.ResetGlobal)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	egressproxy.SetGlobal(egressproxy.Config{ProxyURL: "http://" + addr})
	c, err := NewClient(Config{
		Provider: "tavily",
		Tavily:   ProviderConfig{APIKey: "k", BaseURL: "http://93.184.216.34/search", AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Search(context.Background(), Query{Query: "hello"})
	if !errors.Is(err, ErrProxyRefused) {
		t.Fatalf("expected ErrProxyRefused when dialing closed local proxy %s, got %v", addr, err)
	}
	if got := Reason(err); got != "websearch_proxy_refused" {
		t.Fatalf("Reason(err) = %q, want websearch_proxy_refused", got)
	}
}

func TestGlobalProxyRoutingAndLoopbackBypass(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "")
	t.Cleanup(egressproxy.ResetGlobal)

	var globalCalls, searxCalls int
	globalProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		globalCalls++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[{"title":"Via Global","url":"https://example.com/g","content":"ok"}]}`)
	}))
	defer globalProxy.Close()

	searxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		searxCalls++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[{"title":"Direct SearXNG","url":"https://example.com/x","content":"ok"}]}`)
	}))
	defer searxSrv.Close()

	// Web search routes public endpoints through AEGISS_GLOBAL_PROXY while bypassing loopback SearXNG.
	egressproxy.SetGlobal(egressproxy.Config{ProxyURL: globalProxy.URL})
	c, err := NewClient(Config{
		Provider: "tavily",
		Tavily:   ProviderConfig{APIKey: "k", BaseURL: "http://93.184.216.34/search", AllowHTTP: true},
		SearXNG:  ProviderConfig{BaseURL: searxSrv.URL, AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Search(context.Background(), Query{Query: "hello"})
	if err != nil || globalCalls != 1 || len(res) != 1 || res[0].Title != "Via Global" {
		t.Fatalf("expected global proxy search, got res=%+v err=%v calls=%d", res, err, globalCalls)
	}
	sRes, err := c.SearchWithProvider(context.Background(), "searxng", Query{Query: "hello"})
	if err != nil || searxCalls != 1 || globalCalls != 1 || len(sRes) != 1 || sRes[0].Title != "Direct SearXNG" {
		t.Fatalf("expected loopback searxng to bypass global proxy, got res=%+v err=%v searx=%d global=%d", sRes, err, searxCalls, globalCalls)
	}
}

func TestAutoFallbackTavilyTimeoutToBrave(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")

	var tavilyCalls, braveCalls, ddgCalls atomic.Int32
	releaseTavily := make(chan struct{})
	tavilySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tavilyCalls.Add(1)
		select {
		case <-r.Context().Done():
		case <-releaseTavily:
		case <-time.After(2 * time.Second):
		}
	}))
	defer tavilySrv.Close()
	defer close(releaseTavily)

	braveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		braveCalls.Add(1)
		fmt.Fprint(w, `{"web":{"results":[{"title":"Brave Result","url":"https://brave.example/hit","description":"Fallback hit"}]}}`)
	}))
	defer braveSrv.Close()

	ddgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ddgCalls.Add(1)
		fmt.Fprint(w, `<html><body></body></html>`)
	}))
	defer ddgSrv.Close()

	c, err := NewClient(Config{
		Timeout:    150 * time.Millisecond,
		Tavily:     ProviderConfig{APIKey: "tvly-key", BaseURL: tavilySrv.URL, AllowHTTP: true},
		Brave:      ProviderConfig{APIKey: "brave-key", BaseURL: braveSrv.URL, AllowHTTP: true},
		DuckDuckGo: ProviderConfig{BaseURL: ddgSrv.URL, AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := c.FallbackOrder(), []string{"tavily", "brave", "duckduckgo"}; !slices.Equal(got, want) {
		t.Fatalf("FallbackOrder() = %v, want %v", got, want)
	}

	res, err := c.Search(context.Background(), Query{Query: "aegiss"})
	if err != nil {
		t.Fatalf("expected fallback to brave to succeed, got err=%v", err)
	}
	if len(res) != 1 || res[0].Title != "Brave Result" {
		t.Fatalf("unexpected results: %+v", res)
	}
	if tavilyCalls.Load() != 1 || braveCalls.Load() != 1 || ddgCalls.Load() != 0 {
		t.Fatalf("unexpected call counts: tavily=%d brave=%d ddg=%d", tavilyCalls.Load(), braveCalls.Load(), ddgCalls.Load())
	}

	tool := New(c)
	out, err := tool.Call(context.Background(), []byte(`{"query":"aegiss"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.IsError || !strings.Contains(out.Flatten(), "Web search (brave)") {
		t.Fatalf("expected tool output to report actual provider brave, got: %+v", out)
	}
}

func TestAutoFallbackChainThroughToDuckDuckGo(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")

	releaseTavily := make(chan struct{})
	tavilySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-releaseTavily:
		case <-time.After(2 * time.Second):
		}
	}))
	defer tavilySrv.Close()
	defer close(releaseTavily)

	braveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, "upstream error")
	}))
	defer braveSrv.Close()

	ddgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><body><div class="result"><a class="result__a" href="https://ddg.example/doc">DDG Doc</a><span class="result__snippet">DDG fallback</span></div></body></html>`)
	}))
	defer ddgSrv.Close()

	c, err := NewClient(Config{
		Timeout:    120 * time.Millisecond,
		Tavily:     ProviderConfig{APIKey: "tvly-key", BaseURL: tavilySrv.URL, AllowHTTP: true},
		Brave:      ProviderConfig{APIKey: "brave-key", BaseURL: braveSrv.URL, AllowHTTP: true},
		DuckDuckGo: ProviderConfig{BaseURL: ddgSrv.URL, AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	tool := New(c)
	out, err := tool.Call(context.Background(), []byte(`{"query":"fallback"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	text := out.Flatten()
	if out.IsError || !strings.Contains(text, "Web search (duckduckgo)") || !strings.Contains(text, "https://ddg.example/doc") {
		t.Fatalf("expected tool output from duckduckgo fallback, got: %+v", out)
	}
}

func TestAutoFallbackParentDeadlineBudget(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")

	releaseTavily := make(chan struct{})
	tavilySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-releaseTavily:
		case <-time.After(2 * time.Second):
		}
	}))
	defer tavilySrv.Close()
	defer close(releaseTavily)

	braveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"web":{"results":[{"title":"Budgeted Brave","url":"https://brave.example/budget","description":"Within parent deadline"}]}}`)
	}))
	defer braveSrv.Close()

	ddgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><body></body></html>`)
	}))
	defer ddgSrv.Close()

	c, err := NewClient(Config{
		Tavily:     ProviderConfig{APIKey: "tvly-key", BaseURL: tavilySrv.URL, AllowHTTP: true},
		Brave:      ProviderConfig{APIKey: "brave-key", BaseURL: braveSrv.URL, AllowHTTP: true},
		DuckDuckGo: ProviderConfig{BaseURL: ddgSrv.URL, AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	res, err := c.Search(ctx, Query{Query: "budget"})
	if err != nil {
		t.Fatalf("expected search to budget parent deadline and fall back to brave, got err=%v", err)
	}
	if len(res) != 1 || res[0].Title != "Budgeted Brave" {
		t.Fatalf("unexpected results: %+v", res)
	}
}

func TestAutoFallbackAllFailReturnsAggregatedError(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")

	releaseTavily := make(chan struct{})
	tavilySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-releaseTavily:
		case <-time.After(2 * time.Second):
		}
	}))
	defer tavilySrv.Close()
	defer close(releaseTavily)

	braveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer braveSrv.Close()

	ddgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer ddgSrv.Close()

	c, err := NewClient(Config{
		Timeout:    100 * time.Millisecond,
		Tavily:     ProviderConfig{APIKey: "tvly-key", BaseURL: tavilySrv.URL, AllowHTTP: true},
		Brave:      ProviderConfig{APIKey: "brave-key", BaseURL: braveSrv.URL, AllowHTTP: true},
		DuckDuckGo: ProviderConfig{BaseURL: ddgSrv.URL, AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.Search(context.Background(), Query{Query: "all-fail"})
	var fe *FallbackError
	if !errors.As(err, &fe) {
		t.Fatalf("expected *FallbackError, got %T (%v)", err, err)
	}
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, ErrAuth) || !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected FallbackError to unwrap all constituent errors, got %v", err)
	}

	tool := New(c)
	out, callErr := tool.Call(context.Background(), []byte(`{"query":"all-fail"}`), nil)
	if callErr != nil {
		t.Fatal(callErr)
	}
	text := out.Flatten()
	if !out.IsError || !strings.Contains(text, "Error searching web (tavily -> brave -> duckduckgo):") ||
		!strings.Contains(text, "tavily:") || !strings.Contains(text, "brave:") || !strings.Contains(text, "duckduckgo:") {
		t.Fatalf("unexpected aggregated tool error: %+v", out)
	}
}

func TestExplicitProviderAndSearchWithProviderDoNotFallback(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")

	var braveCalls atomic.Int32
	tavilySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer tavilySrv.Close()

	braveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		braveCalls.Add(1)
		fmt.Fprint(w, `{"web":{"results":[{"title":"Brave","url":"https://brave.example","description":"ok"}]}}`)
	}))
	defer braveSrv.Close()

	pinned, err := NewClient(Config{
		Provider: "tavily",
		Tavily:   ProviderConfig{APIKey: "tvly-key", BaseURL: tavilySrv.URL, AllowHTTP: true},
		Brave:    ProviderConfig{APIKey: "brave-key", BaseURL: braveSrv.URL, AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pinned.Search(context.Background(), Query{Query: "pinned"}); !errors.Is(err, ErrAuth) {
		t.Fatalf("expected pinned tavily search to fail with ErrAuth, got %v", err)
	}
	if braveCalls.Load() != 0 {
		t.Fatalf("pinned provider must not fall back to brave, braveCalls=%d", braveCalls.Load())
	}

	autoClient, err := NewClient(Config{
		Tavily: ProviderConfig{APIKey: "tvly-key", BaseURL: tavilySrv.URL, AllowHTTP: true},
		Brave:  ProviderConfig{APIKey: "brave-key", BaseURL: braveSrv.URL, AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := autoClient.SearchWithProvider(context.Background(), "tavily", Query{Query: "explicit-check"}); !errors.Is(err, ErrAuth) {
		t.Fatalf("expected SearchWithProvider(tavily) to fail with ErrAuth, got %v", err)
	}
	if braveCalls.Load() != 0 {
		t.Fatalf("SearchWithProvider must not fall back to brave, braveCalls=%d", braveCalls.Load())
	}
}

func TestAutoFallbackStopsOnParentCancel(t *testing.T) {
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")

	started := make(chan struct{}, 1)
	releaseTavily := make(chan struct{})
	var braveCalls atomic.Int32

	tavilySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-releaseTavily:
		}
	}))
	defer tavilySrv.Close()
	defer close(releaseTavily)

	braveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		braveCalls.Add(1)
		fmt.Fprint(w, `{"web":{"results":[]}}`)
	}))
	defer braveSrv.Close()

	c, err := NewClient(Config{
		Timeout: 5 * time.Second,
		Tavily:  ProviderConfig{APIKey: "tvly-key", BaseURL: tavilySrv.URL, AllowHTTP: true},
		Brave:   ProviderConfig{APIKey: "brave-key", BaseURL: braveSrv.URL, AllowHTTP: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()

	_, err = c.Search(ctx, Query{Query: "cancel"})
	if err == nil {
		t.Fatal("expected error when parent context is canceled")
	}
	if braveCalls.Load() != 0 {
		t.Fatalf("expected fallback to stop after parent context cancellation, braveCalls=%d", braveCalls.Load())
	}
}
