package kalshi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

const (
	maxResponseBytes = 2 << 20 // 2 MiB
	defaultTimeout   = 20 * time.Second
	maxBatchOrders   = 20
	maxGetRetries    = 2
)

var (
	reSafeTicker = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,120}$`)
	reSafeID     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,120}$`)
	reDigitsOnly = regexp.MustCompile(`^[0-9]{1,20}$`)
)

// Client calls Kalshi Trade API v2 with strict read/trading host separation
// and Demo/Production environment routing.
type Client struct {
	ProdReadURL  string
	ProdTradeURL string
	DemoReadURL  string
	DemoTradeURL string
	HTTPClient   *http.Client
	Now          func() time.Time
}

// NewClient constructs a Client respecting env overrides and Aegiss's egress proxy.
func NewClient() *Client {
	return &Client{
		ProdReadURL:  envOr("AEGISS_KALSHI_PROD_READ_URL", DefaultProdReadURL),
		ProdTradeURL: envOr("AEGISS_KALSHI_PROD_TRADE_URL", DefaultProdTradeURL),
		DemoReadURL:  envOr("AEGISS_KALSHI_DEMO_READ_URL", DefaultDemoReadURL),
		DemoTradeURL: envOr("AEGISS_KALSHI_DEMO_TRADE_URL", DefaultDemoTradeURL),
		HTTPClient: &http.Client{
			Timeout:       defaultTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				Proxy: egressproxy.ProxyFunc(""),
			},
		},
		Now: time.Now,
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv(key)), "/"); v != "" {
		return v
	}
	return fallback
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{
		Timeout:       defaultTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			Proxy: egressproxy.ProxyFunc(""),
		},
	}
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Client) baseURL(env, method string) (string, error) {
	isRead := strings.EqualFold(method, http.MethodGet)
	switch env {
	case EnvProd:
		if isRead {
			return strings.TrimRight(firstNonEmpty(c.ProdReadURL, DefaultProdReadURL), "/"), nil
		}
		return strings.TrimRight(firstNonEmpty(c.ProdTradeURL, DefaultProdTradeURL), "/"), nil
	case EnvDemo:
		if isRead {
			return strings.TrimRight(firstNonEmpty(c.DemoReadURL, DefaultDemoReadURL), "/"), nil
		}
		return strings.TrimRight(firstNonEmpty(c.DemoTradeURL, DefaultDemoTradeURL), "/"), nil
	default:
		return "", fmt.Errorf("invalid kalshi env %q (expected %q or %q)", env, EnvDemo, EnvProd)
	}
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func (c *Client) doJSON(ctx context.Context, env, method, apiPath string, query url.Values, body any, cred *ParsedCredential) (json.RawMessage, error) {
	base, err := c.baseURL(env, method)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(apiPath, "/") {
		apiPath = "/" + apiPath
	}
	u, err := url.Parse(base + apiPath)
	if err != nil {
		return nil, fmt.Errorf("invalid kalshi endpoint URL: %w", err)
	}
	signPath := u.Path // full path including /trade-api/v2, strictly NO query string
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}

	var reqBody []byte
	if body != nil {
		reqBody, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal kalshi request: %w", err)
		}
	}

	isRead := strings.EqualFold(method, http.MethodGet)
	attempts := 1
	if isRead {
		attempts = 1 + maxGetRetries
	}

	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		var reader io.Reader
		if reqBody != nil {
			reader = bytes.NewReader(reqBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "Aegiss-Kalshi/1.0")
		if reqBody != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if cred != nil {
			headers, serr := SignRequest(cred, method, signPath, c.now())
			if serr != nil {
				return nil, serr
			}
			for k, v := range headers {
				req.Header.Set(k, v)
			}
		}

		toolreceipt.RequestURL(ctx, u.String())
		resp, err := c.httpClient().Do(req)
		if err != nil {
			return nil, err
		}
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
		_ = resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		if len(raw) > maxResponseBytes {
			if isRead && query.Get("limit") != "" {
				limit, _ := strconv.Atoi(query.Get("limit"))
				if limit > 1 {
					query.Set("limit", strconv.Itoa(limit/2))
					return c.doJSON(ctx, env, method, apiPath, query, body, cred)
				}
			}
			return nil, errors.New("kalshi API response exceeded 2 MiB limit")
		}
		finalURL := u
		if resp.Request != nil && resp.Request.URL != nil {
			finalURL = resp.Request.URL
		}
		if resp.StatusCode == http.StatusTooManyRequests && isRead && attempt < attempts-1 {
			wait := retryAfterDuration(resp.Header.Get("Retry-After"), attempt)
			select {
			case <-time.After(wait):
				continue
			case <-ctx.Done():
				toolreceipt.Response(ctx, finalURL, resp.StatusCode, raw)
				return nil, ctx.Err()
			}
		}
		toolreceipt.Response(ctx, finalURL, resp.StatusCode, raw)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			snippet := strings.TrimSpace(string(raw))
			if len(snippet) > 500 {
				snippet = snippet[:500]
			}
			if cred != nil {
				snippet = RedactSecrets(snippet, cred.APIKeyID)
			} else {
				snippet = RedactSecrets(snippet)
			}
			lastErr = fmt.Errorf("kalshi API HTTP %d (%s %s): %s", resp.StatusCode, method, apiPath, snippet)
			return nil, lastErr
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			return json.RawMessage(`{}`), nil
		}
		if !json.Valid(trimmed) {
			return nil, errors.New("kalshi API returned invalid JSON")
		}
		return json.RawMessage(trimmed), nil
	}
	return nil, lastErr
}

func retryAfterDuration(header string, attempt int) time.Duration {
	if secs, err := strconv.Atoi(strings.TrimSpace(header)); err == nil && secs > 0 && secs <= 10 {
		return time.Duration(secs) * time.Second
	}
	return time.Duration(250*(1<<attempt)) * time.Millisecond
}

// CallMarket executes a public read-only market research action (zero credentials).
func (c *Client) CallMarket(ctx context.Context, env, action string, params map[string]any) (json.RawMessage, error) {
	switch action {
	case "get_exchange_status":
		return c.doJSON(ctx, env, http.MethodGet, "/exchange/status", nil, nil, nil)
	case "list_series":
		return c.listSeries(ctx, env, params)
	case "get_series":
		ticker := stringParam(params, "series_ticker")
		if ticker == "" {
			ticker = stringParam(params, "ticker")
		}
		if !reSafeTicker.MatchString(ticker) {
			return nil, errors.New("valid series_ticker is required")
		}
		return c.doJSON(ctx, env, http.MethodGet, "/series/"+url.PathEscape(ticker), nil, nil, nil)
	case "list_events":
		return c.listEvents(ctx, env, params)
	case "get_event":
		return c.getEvent(ctx, env, params)
	case "search_markets":
		return c.searchMarkets(ctx, env, params)
	case "get_market":
		ticker := stringParam(params, "ticker")
		if !reSafeTicker.MatchString(ticker) {
			return nil, errors.New("valid market ticker is required")
		}
		return c.doJSON(ctx, env, http.MethodGet, "/markets/"+url.PathEscape(ticker), nil, nil, nil)
	case "get_orderbook":
		return c.getOrderbook(ctx, env, params)
	case "get_trades":
		return c.getTrades(ctx, env, params)
	case "get_candlesticks":
		return c.getCandlesticks(ctx, env, params)
	default:
		return nil, fmt.Errorf("unsupported kalshi_market action %q", action)
	}
}

func (c *Client) listSeries(ctx context.Context, env string, params map[string]any) (json.RawMessage, error) {
	q := url.Values{}
	if cat := stringParam(params, "category"); cat != "" {
		q.Set("category", cat)
	}
	if tags := stringParam(params, "tags"); tags != "" {
		q.Set("tags", tags)
	}
	return c.doJSON(ctx, env, http.MethodGet, "/series", q, nil, nil)
}

func (c *Client) listEvents(ctx context.Context, env string, params map[string]any) (json.RawMessage, error) {
	q := url.Values{}
	q.Set("limit", strconv.Itoa(intParam(params, "limit", 50, 1, 200)))
	if cursor := stringParam(params, "cursor"); cursor != "" {
		q.Set("cursor", cursor)
	}
	if status := stringParam(params, "status"); status != "" {
		q.Set("status", status)
	}
	if st := stringParam(params, "series_ticker"); st != "" {
		if !reSafeTicker.MatchString(st) {
			return nil, errors.New("invalid series_ticker")
		}
		q.Set("series_ticker", st)
	}
	if v, ok := boolParam(params, "with_nested_markets"); ok {
		q.Set("with_nested_markets", strconv.FormatBool(v))
	}
	return c.doJSON(ctx, env, http.MethodGet, "/events", q, nil, nil)
}

func (c *Client) getEvent(ctx context.Context, env string, params map[string]any) (json.RawMessage, error) {
	ticker := stringParam(params, "event_ticker")
	if ticker == "" {
		ticker = stringParam(params, "ticker")
	}
	if !reSafeTicker.MatchString(ticker) {
		return nil, errors.New("valid event_ticker is required")
	}
	q := url.Values{}
	if v, ok := boolParam(params, "with_nested_markets"); ok {
		q.Set("with_nested_markets", strconv.FormatBool(v))
	}
	return c.doJSON(ctx, env, http.MethodGet, "/events/"+url.PathEscape(ticker), q, nil, nil)
}

func (c *Client) searchMarkets(ctx context.Context, env string, params map[string]any) (json.RawMessage, error) {
	q := url.Values{}
	query := strings.ToLower(stringParam(params, "query"))
	limit := intParam(params, "limit", 25, 1, 1000)

	if status := stringParam(params, "status"); status != "" {
		q.Set("status", status)
	} else if query != "" {
		q.Set("status", "open")
	}
	if st := stringParam(params, "series_ticker"); st != "" {
		if !reSafeTicker.MatchString(st) {
			return nil, errors.New("invalid series_ticker")
		}
		q.Set("series_ticker", st)
	}
	if et := stringParam(params, "event_ticker"); et != "" {
		if !reSafeTicker.MatchString(et) {
			return nil, errors.New("invalid event_ticker")
		}
		q.Set("event_ticker", et)
	}
	if tickers := stringParam(params, "tickers"); tickers != "" {
		q.Set("tickers", tickers)
	}
	if mve := stringParam(params, "mve_filter"); mve != "" {
		q.Set("mve_filter", mve)
	}
	for _, key := range []string{"min_created_ts", "max_created_ts", "min_close_ts", "max_close_ts", "min_settled_ts", "max_settled_ts", "min_updated_ts"} {
		if v := stringParam(params, key); v != "" {
			if !reDigitsOnly.MatchString(v) {
				return nil, fmt.Errorf("invalid %s: unix seconds digits only", key)
			}
			q.Set(key, v)
		}
	}
	if cursor := stringParam(params, "cursor"); cursor != "" {
		q.Set("cursor", cursor)
	}

	if query == "" {
		q.Set("limit", strconv.Itoa(limit))
		return c.doJSON(ctx, env, http.MethodGet, "/markets", q, nil, nil)
	}

	q.Set("limit", strconv.Itoa(limit))
	raw, err := c.doJSON(ctx, env, http.MethodGet, "/markets", q, nil, nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Markets []map[string]any `json:"markets"`
		Cursor  string           `json:"cursor"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return raw, nil
	}
	terms := strings.Fields(query)
	matched := make([]map[string]any, 0, min(len(resp.Markets), limit))
	for _, m := range resp.Markets {
		haystack := strings.ToLower(strings.Join([]string{
			strOf(m["ticker"]),
			strOf(m["event_ticker"]),
			strOf(m["title"]),
			strOf(m["subtitle"]),
			strOf(m["yes_sub_title"]),
			strOf(m["no_sub_title"]),
		}, " "))
		ok := true
		for _, term := range terms {
			if !strings.Contains(haystack, term) {
				ok = false
				break
			}
		}
		if ok {
			matched = append(matched, m)
			if len(matched) >= limit {
				break
			}
		}
	}
	return json.Marshal(map[string]any{
		"markets":       matched,
		"matched_count": len(matched),
		"scanned_count": len(resp.Markets),
		"cursor":        resp.Cursor,
		"query":         stringParam(params, "query"),
	})
}

type OrderbookLevel struct {
	Price float64
	Size  float64
}

type DerivedOrderbook struct {
	YesAsksDollars [][2]string `json:"yes_asks_dollars"`
	NoAsksDollars  [][2]string `json:"no_asks_dollars"`
	BestYesBid     string      `json:"best_yes_bid,omitempty"`
	BestYesAsk     string      `json:"best_yes_ask,omitempty"`
	YesMidpoint    string      `json:"yes_midpoint,omitempty"`
	YesSpread      string      `json:"yes_spread,omitempty"`
	BestNoBid      string      `json:"best_no_bid,omitempty"`
	BestNoAsk      string      `json:"best_no_ask,omitempty"`
}

func (c *Client) getOrderbook(ctx context.Context, env string, params map[string]any) (json.RawMessage, error) {
	ticker := stringParam(params, "ticker")
	if !reSafeTicker.MatchString(ticker) {
		return nil, errors.New("valid market ticker is required")
	}
	q := url.Values{}
	if depth := intParam(params, "depth", 0, 1, 100); depth > 0 {
		q.Set("depth", strconv.Itoa(depth))
	}
	raw, err := c.doJSON(ctx, env, http.MethodGet, "/markets/"+url.PathEscape(ticker)+"/orderbook", q, nil, nil)
	if err != nil {
		return nil, err
	}
	return enrichOrderbook(raw), nil
}

func parseBookLevels(raw [][]json.RawMessage, cents bool) []OrderbookLevel {
	levels := make([]OrderbookLevel, 0, len(raw))
	for _, pair := range raw {
		if len(pair) < 2 {
			continue
		}
		p, ok1 := parseJSONFloat(pair[0])
		s, ok2 := parseJSONFloat(pair[1])
		if !ok1 || !ok2 {
			continue
		}
		if cents {
			p = p / 100.0
		}
		levels = append(levels, OrderbookLevel{Price: p, Size: s})
	}
	return levels
}

func parseJSONFloat(raw json.RawMessage) (float64, bool) {
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return f, true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		return f, err == nil
	}
	return 0, false
}

func extractBookSides(raw json.RawMessage) (yesBids, noBids []OrderbookLevel) {
	var env struct {
		OrderbookFP struct {
			YesDollars [][]json.RawMessage `json:"yes_dollars"`
			NoDollars  [][]json.RawMessage `json:"no_dollars"`
		} `json:"orderbook_fp"`
		Orderbook struct {
			YesDollars [][]json.RawMessage `json:"yes_dollars"`
			NoDollars  [][]json.RawMessage `json:"no_dollars"`
			Yes        [][]json.RawMessage `json:"yes"`
			No         [][]json.RawMessage `json:"no"`
		} `json:"orderbook"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, nil
	}
	switch {
	case len(env.OrderbookFP.YesDollars) > 0 || len(env.OrderbookFP.NoDollars) > 0:
		yesBids = parseBookLevels(env.OrderbookFP.YesDollars, false)
		noBids = parseBookLevels(env.OrderbookFP.NoDollars, false)
	case len(env.Orderbook.YesDollars) > 0 || len(env.Orderbook.NoDollars) > 0:
		yesBids = parseBookLevels(env.Orderbook.YesDollars, false)
		noBids = parseBookLevels(env.Orderbook.NoDollars, false)
	default:
		yesBids = parseBookLevels(env.Orderbook.Yes, true)
		noBids = parseBookLevels(env.Orderbook.No, true)
	}
	return yesBids, noBids
}

func deriveOrderbook(raw json.RawMessage) DerivedOrderbook {
	yesBids, noBids := extractBookSides(raw)
	sort.Slice(yesBids, func(i, j int) bool { return yesBids[i].Price > yesBids[j].Price })
	sort.Slice(noBids, func(i, j int) bool { return noBids[i].Price > noBids[j].Price })

	// NO bid at p implies YES ask at 1 - p (sorted ascending by ask price).
	yesAsks := make([]OrderbookLevel, 0, len(noBids))
	for _, nb := range noBids {
		yesAsks = append(yesAsks, OrderbookLevel{Price: clampProb(1.0 - nb.Price), Size: nb.Size})
	}
	sort.Slice(yesAsks, func(i, j int) bool { return yesAsks[i].Price < yesAsks[j].Price })

	// YES bid at p implies NO ask at 1 - p (sorted ascending by ask price).
	noAsks := make([]OrderbookLevel, 0, len(yesBids))
	for _, yb := range yesBids {
		noAsks = append(noAsks, OrderbookLevel{Price: clampProb(1.0 - yb.Price), Size: yb.Size})
	}
	sort.Slice(noAsks, func(i, j int) bool { return noAsks[i].Price < noAsks[j].Price })

	d := DerivedOrderbook{
		YesAsksDollars: make([][2]string, 0, len(yesAsks)),
		NoAsksDollars:  make([][2]string, 0, len(noAsks)),
	}
	for _, a := range yesAsks {
		d.YesAsksDollars = append(d.YesAsksDollars, [2]string{formatPriceDollars(a.Price), formatCountFP(a.Size)})
	}
	for _, a := range noAsks {
		d.NoAsksDollars = append(d.NoAsksDollars, [2]string{formatPriceDollars(a.Price), formatCountFP(a.Size)})
	}
	if len(yesBids) > 0 {
		d.BestYesBid = formatPriceDollars(yesBids[0].Price)
	}
	if len(yesAsks) > 0 {
		d.BestYesAsk = formatPriceDollars(yesAsks[0].Price)
	}
	if len(yesBids) > 0 && len(yesAsks) > 0 {
		mid := (yesBids[0].Price + yesAsks[0].Price) / 2.0
		spread := yesAsks[0].Price - yesBids[0].Price
		d.YesMidpoint = formatPriceDollars(mid)
		d.YesSpread = formatPriceDollars(spread)
	}
	if len(noBids) > 0 {
		d.BestNoBid = formatPriceDollars(noBids[0].Price)
	}
	if len(noAsks) > 0 {
		d.BestNoAsk = formatPriceDollars(noAsks[0].Price)
	}
	return d
}

func enrichOrderbook(raw json.RawMessage) json.RawMessage {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return raw
	}
	m["derived"] = deriveOrderbook(raw)
	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return out
}

func (c *Client) getTrades(ctx context.Context, env string, params map[string]any) (json.RawMessage, error) {
	q := url.Values{}
	if ticker := stringParam(params, "ticker"); ticker != "" {
		if !reSafeTicker.MatchString(ticker) {
			return nil, errors.New("invalid market ticker")
		}
		q.Set("ticker", ticker)
	}
	if v, ok := boolParam(params, "is_block_trade"); ok {
		q.Set("is_block_trade", strconv.FormatBool(v))
	}
	for _, key := range []string{"min_ts", "max_ts"} {
		if v := stringParam(params, key); v != "" {
			if !reDigitsOnly.MatchString(v) {
				return nil, fmt.Errorf("invalid %s: unix seconds digits only", key)
			}
			q.Set(key, v)
		}
	}
	q.Set("limit", strconv.Itoa(intParam(params, "limit", 50, 1, 1000)))
	if cursor := stringParam(params, "cursor"); cursor != "" {
		q.Set("cursor", cursor)
	}
	return c.doJSON(ctx, env, http.MethodGet, "/markets/trades", q, nil, nil)
}

func (c *Client) getCandlesticks(ctx context.Context, env string, params map[string]any) (json.RawMessage, error) {
	ticker := stringParam(params, "ticker")
	if !reSafeTicker.MatchString(ticker) {
		return nil, errors.New("valid market ticker is required")
	}
	period := intParam(params, "period_interval", 60, 1, 1440)
	if period != 1 && period != 60 && period != 1440 {
		return nil, fmt.Errorf("invalid period_interval %d (allowed: 1, 60, 1440)", period)
	}
	startTS := stringParam(params, "start_ts")
	endTS := stringParam(params, "end_ts")
	if !reDigitsOnly.MatchString(startTS) || !reDigitsOnly.MatchString(endTS) {
		return nil, errors.New("valid start_ts and end_ts (unix seconds) are required")
	}

	seriesTicker := stringParam(params, "series_ticker")
	if seriesTicker == "" {
		var err error
		seriesTicker, err = c.resolveSeriesTicker(ctx, env, ticker)
		if err != nil {
			return nil, err
		}
	} else if !reSafeTicker.MatchString(seriesTicker) {
		return nil, errors.New("invalid series_ticker")
	}

	q := url.Values{}
	q.Set("period_interval", strconv.Itoa(period))
	q.Set("start_ts", startTS)
	q.Set("end_ts", endTS)
	if v, ok := boolParam(params, "include_latest_before_start"); ok {
		q.Set("include_latest_before_start", strconv.FormatBool(v))
	}
	path := fmt.Sprintf("/series/%s/markets/%s/candlesticks", url.PathEscape(seriesTicker), url.PathEscape(ticker))
	return c.doJSON(ctx, env, http.MethodGet, path, q, nil, nil)
}

func (c *Client) resolveSeriesTicker(ctx context.Context, env, marketTicker string) (string, error) {
	mRaw, err := c.doJSON(ctx, env, http.MethodGet, "/markets/"+url.PathEscape(marketTicker), nil, nil, nil)
	if err != nil {
		return "", fmt.Errorf("resolve series_ticker from market %s: %w", marketTicker, err)
	}
	var mResp struct {
		Market struct {
			SeriesTicker string `json:"series_ticker"`
			EventTicker  string `json:"event_ticker"`
		} `json:"market"`
	}
	if err := json.Unmarshal(mRaw, &mResp); err != nil {
		return "", err
	}
	if mResp.Market.SeriesTicker != "" {
		return mResp.Market.SeriesTicker, nil
	}
	if mResp.Market.EventTicker == "" {
		return "", fmt.Errorf("could not resolve series_ticker for market %s; please pass series_ticker explicitly", marketTicker)
	}
	eRaw, err := c.doJSON(ctx, env, http.MethodGet, "/events/"+url.PathEscape(mResp.Market.EventTicker), nil, nil, nil)
	if err != nil {
		return "", fmt.Errorf("resolve series_ticker from event %s: %w", mResp.Market.EventTicker, err)
	}
	var eResp struct {
		Event struct {
			SeriesTicker string `json:"series_ticker"`
		} `json:"event"`
	}
	if err := json.Unmarshal(eRaw, &eResp); err != nil {
		return "", err
	}
	if eResp.Event.SeriesTicker == "" {
		return "", fmt.Errorf("could not resolve series_ticker for event %s; please pass series_ticker explicitly", mResp.Market.EventTicker)
	}
	return eResp.Event.SeriesTicker, nil
}

// CallPortfolio executes a read-only authenticated portfolio action (always routed to Read Host).
func (c *Client) CallPortfolio(ctx context.Context, cred *ParsedCredential, action string, params map[string]any) (json.RawMessage, error) {
	if cred == nil {
		return nil, errors.New("kalshi credentials are required")
	}
	switch action {
	case "get_balance":
		q := url.Values{}
		if sa := stringParam(params, "subaccount"); sa != "" {
			q.Set("subaccount", sa)
		}
		return c.doJSON(ctx, cred.Env, http.MethodGet, "/portfolio/balance", q, nil, cred)
	case "get_positions":
		q := url.Values{}
		for _, k := range []string{"ticker", "event_ticker", "settlement_status", "count_filter", "cursor", "subaccount"} {
			if v := stringParam(params, k); v != "" {
				q.Set(k, v)
			}
		}
		q.Set("limit", strconv.Itoa(intParam(params, "limit", 100, 1, 1000)))
		return c.doJSON(ctx, cred.Env, http.MethodGet, "/portfolio/positions", q, nil, cred)
	case "list_orders":
		q := url.Values{}
		for _, k := range []string{"ticker", "event_ticker", "status", "cursor", "subaccount"} {
			if v := stringParam(params, k); v != "" {
				q.Set(k, v)
			}
		}
		for _, k := range []string{"min_ts", "max_ts"} {
			if v := stringParam(params, k); v != "" {
				if !reDigitsOnly.MatchString(v) {
					return nil, fmt.Errorf("invalid %s: unix seconds digits only", k)
				}
				q.Set(k, v)
			}
		}
		q.Set("limit", strconv.Itoa(intParam(params, "limit", 100, 1, 200)))
		return c.doJSON(ctx, cred.Env, http.MethodGet, "/portfolio/orders", q, nil, cred)
	case "get_order":
		id := stringParam(params, "order_id")
		if !reSafeID.MatchString(id) {
			return nil, errors.New("valid order_id is required")
		}
		return c.doJSON(ctx, cred.Env, http.MethodGet, "/portfolio/orders/"+url.PathEscape(id), nil, nil, cred)
	case "list_fills":
		q := url.Values{}
		for _, k := range []string{"ticker", "order_id", "cursor", "subaccount"} {
			if v := stringParam(params, k); v != "" {
				q.Set(k, v)
			}
		}
		for _, k := range []string{"min_ts", "max_ts"} {
			if v := stringParam(params, k); v != "" {
				if !reDigitsOnly.MatchString(v) {
					return nil, fmt.Errorf("invalid %s: unix seconds digits only", k)
				}
				q.Set(k, v)
			}
		}
		q.Set("limit", strconv.Itoa(intParam(params, "limit", 100, 1, 200)))
		return c.doJSON(ctx, cred.Env, http.MethodGet, "/portfolio/fills", q, nil, cred)
	case "list_settlements":
		q := url.Values{}
		for _, k := range []string{"ticker", "event_ticker", "cursor", "subaccount"} {
			if v := stringParam(params, k); v != "" {
				q.Set(k, v)
			}
		}
		for _, k := range []string{"min_ts", "max_ts"} {
			if v := stringParam(params, k); v != "" {
				if !reDigitsOnly.MatchString(v) {
					return nil, fmt.Errorf("invalid %s: unix seconds digits only", k)
				}
				q.Set(k, v)
			}
		}
		q.Set("limit", strconv.Itoa(intParam(params, "limit", 100, 1, 200)))
		return c.doJSON(ctx, cred.Env, http.MethodGet, "/portfolio/settlements", q, nil, cred)
	case "preview_order":
		return c.previewOrder(ctx, cred, params)
	default:
		return nil, fmt.Errorf("unsupported kalshi_portfolio action %q", action)
	}
}

// normalizedOrder holds a validated V2 single-book event-market order.
type normalizedOrder struct {
	Ticker          string
	Side            string // "bid" (buy YES) or "ask" (sell YES / buy NO)
	Price           float64
	Count           float64
	PriceDollars    string
	CountFP         string
	DerivedFrom     string
	Payload         map[string]any
	MaxCostDollars  float64
	EstimatedFeeUSD float64
}

func setExpiration(params, body map[string]any) error {
	exp := stringParam(params, "expiration_time")
	legacy := stringParam(params, "expiration_ts")
	if exp != "" && legacy != "" && exp != legacy {
		return errors.New("conflicting expiration times")
	}
	if exp == "" {
		exp = legacy
	}
	if exp == "" {
		return nil
	}
	n, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || n <= 0 {
		return errors.New("expiration_time must be positive unix seconds")
	}
	body["expiration_time"] = n
	return nil
}

// normalizeOrderParams accepts either V2 single-book (side="bid"|"ask", price)
// or intuitive prediction-market fields (outcome="yes"|"no", action="buy"|"sell", price)
// and converts them into Kalshi's V2 YES-side single-book schema.
func normalizeOrderParams(params map[string]any, generateClientID bool) (normalizedOrder, error) {
	ticker := stringParam(params, "ticker")
	if !reSafeTicker.MatchString(ticker) {
		return normalizedOrder{}, errors.New("valid market ticker is required")
	}

	rawPrice, err := requiredFloatParam(params, "price")
	if err != nil || rawPrice <= 0 || rawPrice >= 1 {
		return normalizedOrder{}, errors.New("price must be a dollar probability strictly between 0 and 1 (e.g. 0.56)")
	}
	count, err := requiredFloatParam(params, "count")
	if err != nil || count <= 0 {
		return normalizedOrder{}, errors.New("count must be a positive number of contracts")
	}

	side := strings.ToLower(stringParam(params, "side"))
	outcome := strings.ToLower(stringParam(params, "outcome"))
	orderAction := strings.ToLower(stringParam(params, "action"))
	yesPrice := rawPrice
	derivedFrom := ""

	switch {
	case side == "bid" || side == "ask":
		derivedFrom = "v2_single_book"
	case outcome != "" || orderAction != "":
		if outcome == "" {
			outcome = "yes"
		}
		if orderAction == "" {
			orderAction = "buy"
		}
		if (outcome != "yes" && outcome != "no") || (orderAction != "buy" && orderAction != "sell") {
			return normalizedOrder{}, errors.New("outcome must be yes|no and action must be buy|sell")
		}
		if outcome == "yes" {
			if orderAction == "buy" {
				side = "bid"
			} else {
				side = "ask"
			}
			yesPrice = rawPrice
		} else {
			// Buying NO at p_no == selling YES (ask) at 1 - p_no.
			// Selling NO at p_no == buying YES (bid) at 1 - p_no.
			if orderAction == "buy" {
				side = "ask"
			} else {
				side = "bid"
			}
			yesPrice = 1.0 - rawPrice
		}
		derivedFrom = fmt.Sprintf("%s_%s_at_%s", orderAction, outcome, formatPriceDollars(rawPrice))
	default:
		return normalizedOrder{}, errors.New("specify side ('bid'|'ask') or outcome ('yes'|'no') + action ('buy'|'sell')")
	}

	yesPrice = clampProb(yesPrice)
	priceStr := formatPriceDollars(yesPrice)
	countStr := formatCountFP(count)

	maxCost := yesPrice * count
	if side == "ask" {
		maxCost = (1.0 - yesPrice) * count
	}
	estFee := estimateTakerFeeUSD(count, yesPrice)

	payload := map[string]any{
		"ticker": ticker,
		"side":   side,
		"count":  countStr,
		"price":  priceStr,
	}

	cid := stringParam(params, "client_order_id")
	if cid == "" && generateClientID {
		cid = uuid.NewString()
	}
	if cid != "" {
		payload["client_order_id"] = cid
	}
	tif := stringParam(params, "time_in_force")
	if tif == "" {
		tif = "good_till_canceled"
	}

	switch tif {
	case "good_till_canceled", "immediate_or_cancel", "fill_or_kill":
		payload["time_in_force"] = tif
	default:
		return normalizedOrder{}, fmt.Errorf("invalid time_in_force %q", tif)
	}
	if err := setExpiration(params, payload); err != nil {
		return normalizedOrder{}, err
	}
	if payload["expiration_time"] != nil && tif != "good_till_canceled" {
		return normalizedOrder{}, errors.New("expiration_time requires good_till_canceled")
	}
	if v, ok := boolParam(params, "post_only"); ok {
		payload["post_only"] = v
	}
	if v, ok := boolParam(params, "reduce_only"); ok {
		payload["reduce_only"] = v
	}
	stp := stringParam(params, "self_trade_prevention_type")
	if stp == "" {
		stp = "taker_at_cross"
	}
	if stp != "maker" && stp != "taker_at_cross" {
		return normalizedOrder{}, errors.New("invalid self_trade_prevention_type")
	}

	payload["self_trade_prevention_type"] = stp
	if v, ok := boolParam(params, "cancel_order_on_pause"); ok {
		payload["cancel_order_on_pause"] = v
	}
	if sa, ok := optionalIntParam(params, "subaccount"); ok {
		payload["subaccount"] = sa
	}
	if ei, ok := optionalIntParam(params, "exchange_index"); ok {
		payload["exchange_index"] = ei
	}

	return normalizedOrder{
		Ticker:          ticker,
		Side:            side,
		Price:           yesPrice,
		Count:           count,
		PriceDollars:    priceStr,
		CountFP:         countStr,
		DerivedFrom:     derivedFrom,
		Payload:         payload,
		MaxCostDollars:  round4(maxCost),
		EstimatedFeeUSD: estFee,
	}, nil
}

func estimateTakerFeeUSD(count, yesPrice float64) float64 {
	// Standard Kalshi taker fee approximation: ceil(0.07 * C * P * (1 - P) * 100) / 100.
	raw := 0.07 * count * yesPrice * (1.0 - yesPrice)
	return math.Ceil(raw*100.0-1e-9) / 100.0
}

func estimateVWAP(levels []OrderbookLevel, targetCount float64, limitPrice float64, isBid bool) (fillable, vwap float64) {
	rem := targetCount
	cost := 0.0
	for _, lv := range levels {
		if rem <= 1e-9 {
			break
		}
		// For bid (buying YES), cross asks with price <= limitPrice.
		// For ask (selling YES), cross bids with price >= limitPrice.
		if isBid && lv.Price > limitPrice+1e-9 {
			break
		}
		if !isBid && lv.Price < limitPrice-1e-9 {
			break
		}
		take := math.Min(rem, lv.Size)
		fillable += take
		cost += take * lv.Price
		rem -= take
	}
	if fillable > 0 {
		vwap = cost / fillable
	}
	return fillable, vwap
}

func (c *Client) previewOrder(ctx context.Context, cred *ParsedCredential, params map[string]any) (json.RawMessage, error) {
	norm, err := normalizeOrderParams(params, false)
	if err != nil {
		return nil, err
	}
	obRaw, err := c.doJSON(ctx, cred.Env, http.MethodGet, "/markets/"+url.PathEscape(norm.Ticker)+"/orderbook", nil, nil, nil)
	if err != nil {
		return nil, err
	}
	balRaw, err := c.doJSON(ctx, cred.Env, http.MethodGet, "/portfolio/balance", nil, nil, cred)
	if err != nil {
		return nil, err
	}
	// Best-effort market metadata lookup to expose exchange_index and status.
	var marketExchangeIndex *int
	var marketStatus string
	if mktRaw, merr := c.doJSON(ctx, cred.Env, http.MethodGet, "/markets/"+url.PathEscape(norm.Ticker), nil, nil, nil); merr == nil {
		var mktResp struct {
			Market struct {
				ExchangeIndex *int   `json:"exchange_index"`
				Status        string `json:"status"`
			} `json:"market"`
		}
		if json.Unmarshal(mktRaw, &mktResp) == nil {
			marketExchangeIndex = mktResp.Market.ExchangeIndex
			marketStatus = mktResp.Market.Status
		}
	}

	yesBids, noBids := extractBookSides(obRaw)
	sort.Slice(yesBids, func(i, j int) bool { return yesBids[i].Price > yesBids[j].Price })
	sort.Slice(noBids, func(i, j int) bool { return noBids[i].Price > noBids[j].Price })
	yesAsks := make([]OrderbookLevel, 0, len(noBids))
	for _, nb := range noBids {
		yesAsks = append(yesAsks, OrderbookLevel{Price: clampProb(1.0 - nb.Price), Size: nb.Size})
	}
	sort.Slice(yesAsks, func(i, j int) bool { return yesAsks[i].Price < yesAsks[j].Price })

	var fillable, vwap float64
	if norm.Side == "bid" {
		fillable, vwap = estimateVWAP(yesAsks, norm.Count, norm.Price, true)
	} else {
		fillable, vwap = estimateVWAP(yesBids, norm.Count, norm.Price, false)
	}

	var balResp struct {
		Balance          int64  `json:"balance"` // cents
		BalanceDollars   string `json:"balance_dollars"`
		BalanceBreakdown []struct {
			ExchangeIndex int    `json:"exchange_index"`
			Balance       string `json:"balance"`
		} `json:"balance_breakdown"`
	}
	_ = json.Unmarshal(balRaw, &balResp)
	totalUSD := float64(balResp.Balance) / 100.0
	if parsed, perr := strconv.ParseFloat(strings.TrimSpace(balResp.BalanceDollars), 64); perr == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
		totalUSD = parsed
	}
	requiredTotal := round4(norm.MaxCostDollars + norm.EstimatedFeeUSD)
	availUSD := totalUSD
	sufficient := totalUSD >= requiredTotal

	preview := map[string]any{
		"env":                      cred.Env,
		"normalized_v2_payload":    norm.Payload,
		"derived_from":             norm.DerivedFrom,
		"max_cost_dollars":         norm.MaxCostDollars,
		"estimated_taker_fee_usd":  norm.EstimatedFeeUSD,
		"fee_note":                 "Estimated using standard Kalshi taker fee formula ceil(0.07*C*P*(1-P)); maker fees may be lower.",
		"estimated_required_usd":   requiredTotal,
		"available_balance_usd":    round4(availUSD),
		"total_balance_usd":        round4(totalUSD),
		"sufficient_balance":       sufficient,
		"immediate_fillable_count": formatCountFP(fillable),
		"immediate_fill_vwap_yes":  formatPriceDollars(vwap),
		"derived_orderbook":        deriveOrderbook(obRaw),
		"will_rest_on_book_approx": fillable+1e-9 < norm.Count,
	}
	if marketExchangeIndex != nil {
		preview["market_exchange_index"] = *marketExchangeIndex
	}
	if marketStatus != "" {
		preview["market_status"] = marketStatus
	}
	if marketExchangeIndex != nil && len(balResp.BalanceBreakdown) > 0 {
		for _, item := range balResp.BalanceBreakdown {
			if item.ExchangeIndex != *marketExchangeIndex {
				continue
			}
			if shardUSD, perr := strconv.ParseFloat(strings.TrimSpace(item.Balance), 64); perr == nil && !math.IsNaN(shardUSD) && !math.IsInf(shardUSD, 0) {
				sufficientShard := shardUSD >= requiredTotal
				needsTransfer := totalUSD >= requiredTotal && !sufficientShard
				preview["shard_balance_usd"] = round4(shardUSD)
				preview["sufficient_shard_balance"] = sufficientShard
				preview["needs_shard_transfer"] = needsTransfer
				preview["available_balance_usd"] = round4(shardUSD)
				preview["sufficient_balance"] = sufficientShard
				if needsTransfer {
					preview["shard_transfer_hint"] = fmt.Sprintf(
						"Total balance ($%.4f) covers this order, but exchange_index=%d only has $%.4f. Call kalshi_trade with action=transfer_shard (destination_exchange_shard=%d, amount_usd=...) before placing the order.",
						totalUSD, *marketExchangeIndex, shardUSD, *marketExchangeIndex,
					)
				}
			}
			break
		}
	}
	return json.Marshal(preview)
}

type normalizedTransferShard struct {
	AmountCenticents         int64
	AmountUSD                float64
	ClientTransferID         string
	SourceExchangeShard      int
	DestinationExchangeShard int
	SourceSubaccount         int
	DestinationSubaccount    int
	Payload                  map[string]any
}

func normalizeTransferShardParams(params map[string]any, generateClientID bool) (normalizedTransferShard, error) {
	srcShard, hasSrc := optionalIntParam(params, "source_exchange_shard")
	if !hasSrc || srcShard < 0 {
		return normalizedTransferShard{}, errors.New("source_exchange_shard must be a non-negative integer")
	}
	dstShard, hasDst := optionalIntParam(params, "destination_exchange_shard")
	if !hasDst || dstShard < 0 {
		return normalizedTransferShard{}, errors.New("destination_exchange_shard must be a non-negative integer")
	}
	srcSub := 0
	if raw := stringParam(params, "source_subaccount"); raw != "" {
		v, ok := optionalIntParam(params, "source_subaccount")
		if !ok || v < 0 {
			return normalizedTransferShard{}, errors.New("source_subaccount must be a non-negative integer")
		}
		srcSub = v
	}
	dstSub := 0
	if raw := stringParam(params, "destination_subaccount"); raw != "" {
		v, ok := optionalIntParam(params, "destination_subaccount")
		if !ok || v < 0 {
			return normalizedTransferShard{}, errors.New("destination_subaccount must be a non-negative integer")
		}
		dstSub = v
	}
	if srcShard == dstShard && srcSub == dstSub {
		return normalizedTransferShard{}, errors.New("source and destination shard/subaccount must differ")
	}

	rawUSD := stringParam(params, "amount_usd")
	rawDollars := stringParam(params, "amount_dollars")
	rawCenticents := stringParam(params, "amount_centicents")
	rawAmount := stringParam(params, "amount")
	provided := 0
	if rawUSD != "" {
		provided++
	}
	if rawDollars != "" {
		provided++
	}
	if rawCenticents != "" {
		provided++
	}
	if rawAmount != "" {
		provided++
	}
	if provided == 0 {
		return normalizedTransferShard{}, errors.New("provide one of amount_usd or amount_centicents")
	}
	if provided > 1 {
		return normalizedTransferShard{}, errors.New("provide only one of amount_usd, amount_dollars, amount_centicents, or amount")
	}

	var centicents int64
	if rawUSD != "" || rawDollars != "" {
		key := "amount_usd"
		if rawDollars != "" {
			key = "amount_dollars"
		}
		usd, err := requiredFloatParam(params, key)
		if err != nil || usd <= 0 {
			return normalizedTransferShard{}, fmt.Errorf("%s must be a positive number", key)
		}
		centicents = int64(math.Round(usd * 10000.0))
		if centicents <= 0 {
			return normalizedTransferShard{}, fmt.Errorf("%s must be at least 0.0001 (1 centicent)", key)
		}
	} else {
		key := "amount_centicents"
		raw := rawCenticents
		if rawAmount != "" {
			key = "amount"
			raw = rawAmount
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			return normalizedTransferShard{}, fmt.Errorf("%s must be a positive integer in centicents", key)
		}
		centicents = n
	}

	clientTransferID := stringParam(params, "client_transfer_id")
	if clientTransferID != "" {
		if !reSafeID.MatchString(clientTransferID) {
			return normalizedTransferShard{}, errors.New("invalid client_transfer_id")
		}
	} else if generateClientID {
		clientTransferID = uuid.NewString()
	}

	payload := map[string]any{
		"amount":                     centicents,
		"source_exchange_shard":      srcShard,
		"destination_exchange_shard": dstShard,
		"source_subaccount":          srcSub,
		"destination_subaccount":     dstSub,
	}
	if clientTransferID != "" {
		payload["client_transfer_id"] = clientTransferID
	}

	return normalizedTransferShard{
		AmountCenticents:         centicents,
		AmountUSD:                float64(centicents) / 10000.0,
		ClientTransferID:         clientTransferID,
		SourceExchangeShard:      srcShard,
		DestinationExchangeShard: dstShard,
		SourceSubaccount:         srcSub,
		DestinationSubaccount:    dstSub,
		Payload:                  payload,
	}, nil
}

// CallTrade executes a V2 event-market write operation (always routed to Trading Host).
func (c *Client) CallTrade(ctx context.Context, cred *ParsedCredential, action string, params map[string]any) (json.RawMessage, string, error) {
	if cred == nil {
		return nil, "", errors.New("kalshi credentials are required")
	}
	switch action {
	case "place_order":
		norm, err := normalizeOrderParams(params, true)
		if err != nil {
			return nil, "", err
		}
		raw, err := c.doJSON(ctx, cred.Env, http.MethodPost, "/portfolio/events/orders", nil, norm.Payload, cred)
		if err != nil {
			return raw, "", fmt.Errorf("client_order_id=%s: %w", norm.Payload["client_order_id"], err)
		}
		id := extractOrderID(raw)
		if id == "" {
			return raw, "", fmt.Errorf("client_order_id=%s: missing order_id; reconcile before retrying", norm.Payload["client_order_id"])
		}
		return raw, id, nil

	case "batch_place_orders":
		rawList, ok := params["orders"].([]any)
		if !ok || len(rawList) == 0 {
			return nil, "", errors.New("orders array is required and must be non-empty")
		}
		if len(rawList) > maxBatchOrders {
			return nil, "", fmt.Errorf("batch_place_orders supports at most %d orders per batch", maxBatchOrders)
		}
		orders := make([]map[string]any, 0, len(rawList))
		seen := make(map[string]bool)
		for i, item := range rawList {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, "", fmt.Errorf("orders[%d] must be an object", i)
			}
			norm, err := normalizeOrderParams(m, true)
			if err != nil {
				return nil, "", fmt.Errorf("orders[%d]: %w", i, err)
			}
			cid := norm.Payload["client_order_id"].(string)
			if seen[cid] {
				return nil, "", fmt.Errorf("duplicate client_order_id at orders[%d]", i)
			}
			seen[cid] = true
			orders = append(orders, norm.Payload)
		}
		raw, err := c.doJSON(ctx, cred.Env, http.MethodPost, "/portfolio/events/orders/batched", nil, map[string]any{"orders": orders}, cred)
		return raw, extractOrderID(raw), batchError(raw, err, len(orders))

	case "amend_order":
		id := stringParam(params, "order_id")
		if !reSafeID.MatchString(id) {
			return nil, "", errors.New("valid order_id is required")
		}
		price, err := requiredFloatParam(params, "price")
		if err != nil || price <= 0 || price >= 1 {
			return nil, "", errors.New("price must be strictly between 0 and 1")
		}
		count, err := requiredFloatParam(params, "count")
		if err != nil || count <= 0 {
			return nil, "", errors.New("count must be positive")
		}
		body := map[string]any{
			"price": formatPriceDollars(price),
			"count": formatCountFP(count),
		}
		if err := setExpiration(params, body); err != nil {
			return nil, "", err
		}
		if ei, ok := optionalIntParam(params, "exchange_index"); ok {
			body["exchange_index"] = ei
		}
		if mt := stringParam(params, "market_ticker"); mt != "" {
			if !reSafeTicker.MatchString(mt) {
				return nil, "", errors.New("invalid market_ticker")
			}
			body["market_ticker"] = mt
		}
		raw, err := c.doJSON(ctx, cred.Env, http.MethodPost, "/portfolio/events/orders/"+url.PathEscape(id)+"/amend", nil, body, cred)
		return raw, id, err

	case "decrease_order":
		id := stringParam(params, "order_id")
		if !reSafeID.MatchString(id) {
			return nil, "", errors.New("valid order_id is required")
		}
		reduceBy, hasBy := optionalFloatParam(params, "reduce_by")
		reduceTo, hasTo := optionalFloatParam(params, "reduce_to")
		if hasBy == hasTo {
			return nil, "", errors.New("provide exactly one of reduce_by or reduce_to")
		}
		body := map[string]any{}
		if hasBy {
			if reduceBy <= 0 {
				return nil, "", errors.New("reduce_by must be positive")
			}
			body["reduce_by"] = formatCountFP(reduceBy)
		} else {
			if reduceTo < 0 {
				return nil, "", errors.New("reduce_to must be non-negative")
			}
			body["reduce_to"] = formatCountFP(reduceTo)
		}
		if ei, ok := optionalIntParam(params, "exchange_index"); ok {
			body["exchange_index"] = ei
		}
		if mt := stringParam(params, "market_ticker"); mt != "" {
			if !reSafeTicker.MatchString(mt) {
				return nil, "", errors.New("invalid market_ticker")
			}
			body["market_ticker"] = mt
		}
		raw, err := c.doJSON(ctx, cred.Env, http.MethodPost, "/portfolio/events/orders/"+url.PathEscape(id)+"/decrease", nil, body, cred)
		return raw, id, err

	case "cancel_order":
		id := stringParam(params, "order_id")
		if !reSafeID.MatchString(id) {
			return nil, "", errors.New("valid order_id is required")
		}
		var q url.Values
		if ei, ok := optionalIntParam(params, "exchange_index"); ok {
			q = url.Values{}
			q.Set("exchange_index", strconv.Itoa(ei))
		}
		if mt := stringParam(params, "market_ticker"); mt != "" {
			if !reSafeTicker.MatchString(mt) {
				return nil, "", errors.New("invalid market_ticker")
			}
			if q == nil {
				q = url.Values{}
			}
			q.Set("market_ticker", mt)
		}
		raw, err := c.doJSON(ctx, cred.Env, http.MethodDelete, "/portfolio/events/orders/"+url.PathEscape(id), q, nil, cred)
		return raw, id, err

	case "batch_cancel_orders":
		rawIDs, ok := params["ids"].([]any)
		if !ok || len(rawIDs) == 0 {
			return nil, "", errors.New("ids array is required and must be non-empty")
		}
		if len(rawIDs) > maxBatchOrders {
			return nil, "", fmt.Errorf("batch_cancel_orders supports at most %d ids per batch", maxBatchOrders)
		}
		ids := make([]string, 0, len(rawIDs))
		for i, v := range rawIDs {
			s := strings.TrimSpace(strOf(v))
			if !reSafeID.MatchString(s) {
				return nil, "", fmt.Errorf("invalid ids[%d]", i)
			}
			ids = append(ids, s)
		}
		raw, err := c.doJSON(ctx, cred.Env, http.MethodDelete, "/portfolio/events/orders/batched", nil, map[string]any{"ids": ids}, cred)
		return raw, "", batchError(raw, err, len(ids))

	case "cancel_all_orders":
		q := url.Values{}
		if ticker := stringParam(params, "ticker"); ticker != "" {
			if !reSafeTicker.MatchString(ticker) {
				return nil, "", errors.New("invalid ticker")
			}
			q.Set("ticker", ticker)
		}
		if sa := stringParam(params, "subaccount"); sa != "" {
			q.Set("subaccount", sa)
		}
		raw, err := c.doJSON(ctx, cred.Env, http.MethodDelete, "/portfolio/events/orders", q, nil, cred)
		return raw, "", err

	case "transfer_shard":
		norm, err := normalizeTransferShardParams(params, true)
		if err != nil {
			return nil, "", err
		}
		raw, err := c.doJSON(ctx, cred.Env, http.MethodPost, "/portfolio/intra_exchange_instance_transfer", nil, norm.Payload, cred)
		if err != nil {
			return raw, "", fmt.Errorf("client_transfer_id=%s: %w", norm.ClientTransferID, err)
		}
		return raw, norm.ClientTransferID, nil

	default:
		return nil, "", fmt.Errorf("unsupported kalshi_trade action %q", action)
	}
}

func batchError(raw json.RawMessage, err error, want int) error {
	if err != nil {
		return err
	}
	var result struct {
		Orders []struct {
			Error    json.RawMessage `json:"error"`
			OrderID  string          `json:"order_id"`
			ClientID string          `json:"client_order_id"`
		} `json:"orders"`
	}
	if json.Unmarshal(raw, &result) != nil || len(result.Orders) != want {
		return errors.New("incomplete batch response; reconcile orders before retrying")
	}
	var failed []string
	for i, item := range result.Orders {
		if item.OrderID == "" || (len(item.Error) > 0 && string(item.Error) != "null") {
			failed = append(failed, fmt.Sprintf("[%d] client_order_id=%s order_id=%s error=%.200s", i, item.ClientID, item.OrderID, item.Error))
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("batch failed %d/%d; reconcile before retrying: %s", len(failed), want, strings.Join(failed, ", "))
	}
	return nil
}

func extractOrderID(raw json.RawMessage) string {
	var resp struct {
		Order struct {
			OrderID string `json:"order_id"`
		} `json:"order"`
		OrderID string `json:"order_id"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return ""
	}
	if resp.Order.OrderID != "" {
		return resp.Order.OrderID
	}
	return resp.OrderID
}

func clampProb(p float64) float64 {
	if p < 0.0001 {
		return 0.0001
	}
	if p > 0.9999 {
		return 0.9999
	}
	return math.Round(p*10000) / 10000
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func formatPriceDollars(p float64) string {
	return fmt.Sprintf("%.4f", math.Round(p*10000)/10000)
}

func formatCountFP(c float64) string {
	return fmt.Sprintf("%.2f", math.Round(c*100)/100)
}

func strOf(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return strings.TrimSpace(t.String())
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	default:
		return strings.TrimSpace(fmt.Sprint(t))
	}
}

func stringParam(params map[string]any, key string) string {
	if params == nil {
		return ""
	}
	return strOf(params[key])
}

func intParam(params map[string]any, key string, def, minVal, maxVal int) int {
	raw := stringParam(params, key)
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	if n < minVal {
		return minVal
	}
	if n > maxVal {
		return maxVal
	}
	return n
}

func optionalIntParam(params map[string]any, key string) (int, bool) {
	raw := stringParam(params, key)
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil
}

func boolParam(params map[string]any, key string) (bool, bool) {
	if params == nil {
		return false, false
	}
	v, ok := params[key]
	if !ok || v == nil {
		return false, false
	}
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(t))
		return b, err == nil
	default:
		return false, false
	}
}

func requiredFloatParam(params map[string]any, key string) (float64, error) {
	raw := stringParam(params, key)
	if raw == "" {
		return 0, fmt.Errorf("%s is required", key)
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("%s must be a valid number", key)
	}
	return f, nil
}

func optionalFloatParam(params map[string]any, key string) (float64, bool) {
	raw := stringParam(params, key)
	if raw == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}
