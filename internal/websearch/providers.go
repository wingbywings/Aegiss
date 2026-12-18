package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/wingbywings/Aegiss/internal/httpidentity"
	"github.com/wingbywings/Aegiss/internal/webfetch"
	"golang.org/x/net/html"
	"golang.org/x/net/http/httpproxy"
)

func proxyFromEnv(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	return httpproxy.FromEnvironment().ProxyFunc()(req.URL)
}

func newSearchHTTPClient(proxyRaw string, useProxy, allowPrivate bool, timeout time.Duration) *http.Client {
	tr := &http.Transport{}
	if useProxy {
		if strings.TrimSpace(proxyRaw) != "" {
			if pu, err := url.Parse(strings.TrimSpace(proxyRaw)); err == nil {
				tr.Proxy = http.ProxyURL(pu)
			}
		} else {
			tr.Proxy = proxyFromEnv
		}
	} else if !allowPrivate {
		tr.DialContext = webfetch.DialPublicContext
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			if !allowPrivate {
				if err := webfetch.ValidatePublicURL(req.URL.String()); err != nil {
					return err
				}
				if useProxy && tr.Proxy != nil {
					if pu, err := tr.Proxy(req); err == nil && pu != nil {
						if err := webfetch.ValidateProxyTarget(req.Context(), req.URL.String()); err != nil {
							return err
						}
					}
				}
			}
			return nil
		},
	}
}

func (rt *providerRuntime) doRequest(ctx context.Context, req *http.Request) (int, []byte, error) {
	httpClient := rt.directHTTP
	useProxy := rt.proxy != ""
	if !useProxy {
		if pu, err := proxyFromEnv(req); err == nil && pu != nil {
			useProxy = true
		}
	}
	if useProxy {
		if !rt.allowPrivate {
			if err := webfetch.ValidateProxyTarget(ctx, req.URL.String()); err != nil {
				return 0, nil, err
			}
		}
		httpClient = rt.proxyHTTP
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, classifyTransportError(err, useProxy)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("%w: %v", ErrNetwork, err)
	}
	return resp.StatusCode, body, nil
}

func classifyTransportError(err error, useProxy bool) error {
	if errors.Is(err, webfetch.ErrBlockedPrivateAddress) || errors.Is(err, webfetch.ErrSyntheticDNS) {
		return err
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	if useProxy {
		lower := strings.ToLower(err.Error())
		if errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(lower, "connection refused") {
			return fmt.Errorf("%w: %v", ErrProxyRefused, err)
		}
		if strings.Contains(lower, "proxyconnect") || strings.Contains(lower, "socks connect") {
			return fmt.Errorf("%w: %v", ErrProxyNetwork, err)
		}
	}
	return fmt.Errorf("%w: %v", ErrNetwork, err)
}

func classifyHTTPError(provider string, status int, body []byte) error {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: %s returned HTTP %d", ErrAuth, provider, status)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w: %s returned HTTP 429", ErrRateLimited, provider)
	default:
		if msg != "" {
			return fmt.Errorf("%w: %s returned HTTP %d: %s", ErrProvider, provider, status, msg)
		}
		return fmt.Errorf("%w: %s returned HTTP %d", ErrProvider, provider, status)
	}
}

// ── Tavily ─────────────────────────────────────────────────────────────────

func (rt *providerRuntime) searchTavily(ctx context.Context, q Query) ([]Result, error) {
	endpoint := strings.TrimRight(rt.cfg.BaseURL, "/")
	if endpoint == "" {
		endpoint = "https://api.tavily.com/search"
	} else if !strings.HasSuffix(endpoint, "/search") {
		endpoint += "/search"
	}
	payload := map[string]any{
		"api_key":      rt.cfg.APIKey,
		"query":        q.Query,
		"max_results":  q.Limit,
		"search_depth": "basic",
	}
	if q.Site != "" {
		payload["include_domains"] = []string{q.Site}
	}
	if q.TimeRange != "" {
		payload["time_range"] = q.TimeRange
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrURL, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", httpidentity.UserAgent())

	status, body, err := rt.doRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError("tavily", status, body)
	}
	var parsed struct {
		Results []struct {
			Title         string `json:"title"`
			URL           string `json:"url"`
			Content       string `json:"content"`
			PublishedDate string `json:"published_date"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("%w: invalid tavily response: %v", ErrProvider, err)
	}
	out := make([]Result, 0, min(len(parsed.Results), q.Limit))
	for _, item := range parsed.Results {
		if strings.TrimSpace(item.URL) == "" {
			continue
		}
		out = append(out, Result{
			Title:   fallbackTitle(item.Title, item.URL),
			URL:     strings.TrimSpace(item.URL),
			Snippet: strings.TrimSpace(item.Content),
			Date:    strings.TrimSpace(item.PublishedDate),
		})
		if len(out) >= q.Limit {
			break
		}
	}
	return out, nil
}

// ── Brave ──────────────────────────────────────────────────────────────────

func (rt *providerRuntime) searchBrave(ctx context.Context, q Query) ([]Result, error) {
	endpoint := strings.TrimRight(rt.cfg.BaseURL, "/")
	if endpoint == "" {
		endpoint = "https://api.search.brave.com/res/v1/web/search"
	} else if !strings.HasSuffix(endpoint, "/web/search") && !strings.HasSuffix(endpoint, "/search") {
		endpoint += "/res/v1/web/search"
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrURL, err)
	}
	params := u.Query()
	params.Set("q", effectiveQueryString(q))
	params.Set("count", fmt.Sprintf("%d", q.Limit))
	switch q.TimeRange {
	case "day":
		params.Set("freshness", "pd")
	case "week":
		params.Set("freshness", "pw")
	case "month":
		params.Set("freshness", "pm")
	case "year":
		params.Set("freshness", "py")
	}
	u.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrURL, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", rt.cfg.APIKey)
	req.Header.Set("User-Agent", httpidentity.UserAgent())

	status, body, err := rt.doRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError("brave", status, body)
	}
	var parsed struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
				Age         string `json:"age"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("%w: invalid brave response: %v", ErrProvider, err)
	}
	out := make([]Result, 0, min(len(parsed.Web.Results), q.Limit))
	for _, item := range parsed.Web.Results {
		if strings.TrimSpace(item.URL) == "" {
			continue
		}
		out = append(out, Result{
			Title:   fallbackTitle(item.Title, item.URL),
			URL:     strings.TrimSpace(item.URL),
			Snippet: strings.TrimSpace(item.Description),
			Date:    strings.TrimSpace(item.Age),
		})
		if len(out) >= q.Limit {
			break
		}
	}
	return out, nil
}

// ── Serper ─────────────────────────────────────────────────────────────────

func (rt *providerRuntime) searchSerper(ctx context.Context, q Query) ([]Result, error) {
	endpoint := strings.TrimRight(rt.cfg.BaseURL, "/")
	if endpoint == "" {
		endpoint = "https://google.serper.dev/search"
	} else if !strings.HasSuffix(endpoint, "/search") {
		endpoint += "/search"
	}
	payload := map[string]any{
		"q":   effectiveQueryString(q),
		"num": q.Limit,
	}
	switch q.TimeRange {
	case "day":
		payload["tbs"] = "qdr:d"
	case "week":
		payload["tbs"] = "qdr:w"
	case "month":
		payload["tbs"] = "qdr:m"
	case "year":
		payload["tbs"] = "qdr:y"
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrURL, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-API-KEY", rt.cfg.APIKey)
	req.Header.Set("User-Agent", httpidentity.UserAgent())

	status, body, err := rt.doRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError("serper", status, body)
	}
	var parsed struct {
		Organic []struct {
			Title   string `json:"title"`
			Link    string `json:"link"`
			Snippet string `json:"snippet"`
			Date    string `json:"date"`
		} `json:"organic"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("%w: invalid serper response: %v", ErrProvider, err)
	}
	out := make([]Result, 0, min(len(parsed.Organic), q.Limit))
	for _, item := range parsed.Organic {
		if strings.TrimSpace(item.Link) == "" {
			continue
		}
		out = append(out, Result{
			Title:   fallbackTitle(item.Title, item.Link),
			URL:     strings.TrimSpace(item.Link),
			Snippet: strings.TrimSpace(item.Snippet),
			Date:    strings.TrimSpace(item.Date),
		})
		if len(out) >= q.Limit {
			break
		}
	}
	return out, nil
}

// ── SearXNG ────────────────────────────────────────────────────────────────

func (rt *providerRuntime) searchSearXNG(ctx context.Context, q Query) ([]Result, error) {
	endpoint := strings.TrimRight(rt.cfg.BaseURL, "/")
	if !strings.HasSuffix(endpoint, "/search") {
		endpoint += "/search"
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrURL, err)
	}
	params := u.Query()
	params.Set("q", effectiveQueryString(q))
	params.Set("format", "json")
	if q.TimeRange != "" {
		params.Set("time_range", q.TimeRange)
	}
	u.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrURL, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", httpidentity.UserAgent())
	if rt.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+rt.cfg.APIKey)
	}

	status, body, err := rt.doRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError("searxng", status, body)
	}
	var parsed struct {
		Results []struct {
			Title         string `json:"title"`
			URL           string `json:"url"`
			Content       string `json:"content"`
			PublishedDate string `json:"publishedDate"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("%w: invalid searxng response: %v", ErrProvider, err)
	}
	out := make([]Result, 0, min(len(parsed.Results), q.Limit))
	for _, item := range parsed.Results {
		if strings.TrimSpace(item.URL) == "" {
			continue
		}
		out = append(out, Result{
			Title:   fallbackTitle(item.Title, item.URL),
			URL:     strings.TrimSpace(item.URL),
			Snippet: strings.TrimSpace(item.Content),
			Date:    strings.TrimSpace(item.PublishedDate),
		})
		if len(out) >= q.Limit {
			break
		}
	}
	return out, nil
}

// ── DuckDuckGo (zero-config fallback) ──────────────────────────────────────

func (rt *providerRuntime) searchDuckDuckGo(ctx context.Context, q Query) ([]Result, error) {
	endpoint := strings.TrimRight(rt.cfg.BaseURL, "/")
	if endpoint == "" {
		endpoint = "https://html.duckduckgo.com/html/"
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrURL, err)
	}
	params := u.Query()
	params.Set("q", effectiveQueryString(q))
	switch q.TimeRange {
	case "day":
		params.Set("df", "d")
	case "week":
		params.Set("df", "w")
	case "month":
		params.Set("df", "m")
	case "year":
		params.Set("df", "y")
	}
	u.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrURL, err)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("User-Agent", httpidentity.UserAgent())

	status, body, err := rt.doRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	if status == http.StatusAccepted || status == http.StatusForbidden || status == http.StatusTooManyRequests {
		return nil, fmt.Errorf("%w: DuckDuckGo blocked or rate-limited the request (HTTP %d); configure Tavily, Brave, Serper, or SearXNG in Settings", ErrRateLimited, status)
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError("duckduckgo", status, body)
	}
	htmlBody := string(body)
	if looksLikeBotChallenge(htmlBody) {
		return nil, fmt.Errorf("%w: DuckDuckGo returned an anti-bot challenge; configure Tavily, Brave, Serper, or SearXNG in Settings", ErrRateLimited)
	}
	return parseDuckDuckGoHTML(htmlBody, q.Limit)
}

func looksLikeBotChallenge(raw string) bool {
	lower := strings.ToLower(raw)
	for _, marker := range []string{
		"anomaly.js",
		"bots use duckduckgo",
		"g-recaptcha",
		"cf-turnstile",
		"challenge-form",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func parseDuckDuckGoHTML(raw string, limit int) ([]Result, error) {
	doc, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: parse duckduckgo HTML: %v", ErrProvider, err)
	}
	var results []Result
	seen := map[string]bool{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if len(results) >= limit {
			return
		}
		if n.Type == html.ElementNode && hasClass(n, "result") && !hasClass(n, "result--ad") {
			if r, ok := extractDDGResult(n); ok && !seen[r.URL] {
				seen[r.URL] = true
				results = append(results, r)
				return
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	return results, nil
}

func extractDDGResult(root *html.Node) (Result, bool) {
	var title, rawHref, snippet string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if n.Data == "a" && hasClass(n, "result__a") && rawHref == "" {
				rawHref = getAttr(n, "href")
				title = extractText(n)
			} else if hasClass(n, "result__snippet") && snippet == "" {
				snippet = extractText(n)
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(root)
	resolved := unwrapDDGURL(rawHref)
	if resolved == "" {
		return Result{}, false
	}
	return Result{
		Title:   fallbackTitle(title, resolved),
		URL:     resolved,
		Snippet: strings.TrimSpace(snippet),
	}, true
}

func unwrapDDGURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if strings.HasPrefix(u.Path, "/l/") || strings.Contains(u.Host, "duckduckgo.com") {
		if uddg := u.Query().Get("uddg"); uddg != "" {
			if target, err := url.Parse(uddg); err == nil && (target.Scheme == "http" || target.Scheme == "https") {
				return target.String()
			}
		}
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		return u.String()
	}
	return ""
}

func hasClass(n *html.Node, want string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, cls := range strings.Fields(a.Val) {
				if cls == want {
					return true
				}
			}
		}
	}
	return false
}

func getAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func extractText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		for ch := cur.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func fallbackTitle(title, u string) string {
	t := strings.TrimSpace(title)
	if t != "" {
		return t
	}
	return u
}
