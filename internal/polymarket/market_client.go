package polymarket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

const (
	maxMarketResponseBytes = 2 << 20 // 2 MiB
	defaultMarketTimeout   = 20 * time.Second
)

var (
	reSafeSlug   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,200}$`)
	reDigitsOnly = regexp.MustCompile(`^[0-9]{1,80}$`)
	reHexAddr    = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)
	reHexCondID  = regexp.MustCompile(`^0x[0-9a-fA-F]{64}$`)
)

// MarketClient calls Polymarket's public read-only Gamma, CLOB, and Data APIs.
// It never accesses wallet files, private keys, or signing credentials.
type MarketClient struct {
	GammaURL   string
	CLOBURL    string
	DataURL    string
	HTTPClient *http.Client
}

// NewMarketClient creates a MarketClient respecting env overrides and global egress proxy.
func NewMarketClient() *MarketClient {
	gamma := strings.TrimRight(strings.TrimSpace(os.Getenv("AEGISS_POLYMARKET_GAMMA_URL")), "/")
	if gamma == "" {
		gamma = DefaultGammaURL
	}
	clob := strings.TrimRight(strings.TrimSpace(os.Getenv("AEGISS_POLYMARKET_CLOB_URL")), "/")
	if clob == "" {
		clob = DefaultCLOBURL
	}
	data := strings.TrimRight(strings.TrimSpace(os.Getenv("AEGISS_POLYMARKET_DATA_URL")), "/")
	if data == "" {
		data = DefaultDataURL
	}
	return &MarketClient{
		GammaURL: gamma,
		CLOBURL:  clob,
		DataURL:  data,
		HTTPClient: &http.Client{
			Timeout: defaultMarketTimeout,
			Transport: &http.Transport{
				Proxy: egressproxy.ProxyFunc(""),
			},
		},
	}
}

func (c *MarketClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{
		Timeout: defaultMarketTimeout,
		Transport: &http.Transport{
			Proxy: egressproxy.ProxyFunc(""),
		},
	}
}

func (c *MarketClient) getJSON(ctx context.Context, baseURL, path string, query url.Values) (json.RawMessage, error) {
	u, err := url.Parse(strings.TrimRight(baseURL, "/") + path)
	if err != nil {
		return nil, fmt.Errorf("invalid endpoint URL: %w", err)
	}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Aegiss-Polymarket/1.0")
	toolreceipt.RequestURL(ctx, u.String())
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMarketResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxMarketResponseBytes {
		for _, key := range []string{"limit", "limit_per_type"} {
			limit, _ := strconv.Atoi(query.Get(key))
			if limit > 1 {
				if key == "limit_per_type" && query.Get("page") != "" && query.Get("page") != "1" {
					break
				}
				query.Set(key, strconv.Itoa(limit/2))
				return c.getJSON(ctx, baseURL, path, query)
			}
		}
		return nil, errors.New("polymarket response exceeded 2 MiB limit")
	}
	finalURL := u
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL
	}
	toolreceipt.Response(ctx, finalURL, resp.StatusCode, body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 400 {
			snippet = snippet[:400]
		}
		return nil, fmt.Errorf("polymarket API HTTP %d: %s", resp.StatusCode, snippet)
	}
	if !json.Valid(body) {
		return nil, errors.New("polymarket API returned invalid JSON")
	}
	return json.RawMessage(body), nil
}

// Call executes one validated read-only market research action.
func (c *MarketClient) Call(ctx context.Context, action string, params map[string]any) (json.RawMessage, error) {
	switch action {
	case "search_markets":
		return c.searchMarkets(ctx, params)
	case "get_event":
		return c.getEvent(ctx, params)
	case "get_market":
		return c.getMarket(ctx, params)
	case "get_orderbook":
		return c.getOrderbook(ctx, params)
	case "get_midpoint_spread":
		return c.getMidpointSpread(ctx, params)
	case "get_price_history":
		return c.getPriceHistory(ctx, params)
	case "get_public_positions":
		return c.getPublicPositions(ctx, params)
	default:
		return nil, fmt.Errorf("unsupported market action %q", action)
	}
}

func (c *MarketClient) searchMarkets(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	q := url.Values{}
	query := stringParam(params, "query")
	limit := intParam(params, "limit", 20, 1, 100)
	offset := intParam(params, "offset", 0, 0, 10000)

	if query != "" {
		q.Set("q", query)
		q.Set("limit_per_type", strconv.Itoa(limit))
		if page := intParam(params, "page", 0, 0, 1000); page > 0 {
			q.Set("page", strconv.Itoa(page))
		}
		if v, ok := boolParam(params, "keep_closed_markets"); ok {
			q.Set("keep_closed_markets", strconv.Itoa(boolToInt(v)))
		}
		return c.getJSON(ctx, c.GammaURL, "/public-search", q)
	}

	q.Set("limit", strconv.Itoa(limit))
	q.Set("offset", strconv.Itoa(offset))
	if v, ok := boolParam(params, "active"); ok {
		q.Set("active", strconv.FormatBool(v))
	} else {
		q.Set("active", "true")
	}
	if v, ok := boolParam(params, "closed"); ok {
		q.Set("closed", strconv.FormatBool(v))
	} else {
		q.Set("closed", "false")
	}
	if order := stringParam(params, "order"); order != "" {
		q.Set("order", order)
	} else {
		q.Set("order", "volume24hr")
	}
	if v, ok := boolParam(params, "ascending"); ok {
		q.Set("ascending", strconv.FormatBool(v))
	} else {
		q.Set("ascending", "false")
	}
	if tag := stringParam(params, "tag_id"); tag != "" {
		if !reDigitsOnly.MatchString(tag) {
			return nil, errors.New("invalid tag_id: digits only")
		}
		q.Set("tag_id", tag)
	}
	return c.getJSON(ctx, c.GammaURL, "/markets", q)
}

func (c *MarketClient) getEvent(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	if id := stringParam(params, "event_id"); id != "" {
		if !reDigitsOnly.MatchString(id) {
			return nil, errors.New("invalid event_id: digits only")
		}
		return c.getJSON(ctx, c.GammaURL, "/events/"+id, nil)
	}
	if slug := stringParam(params, "slug"); slug != "" {
		if !reSafeSlug.MatchString(slug) {
			return nil, errors.New("invalid event slug")
		}
		return c.getJSON(ctx, c.GammaURL, "/events/slug/"+url.PathEscape(slug), nil)
	}
	return nil, errors.New("event_id or slug is required")
}

func (c *MarketClient) getMarket(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	if id := stringParam(params, "market_id"); id != "" {
		if !reDigitsOnly.MatchString(id) {
			return nil, errors.New("invalid market_id: digits only")
		}
		return c.getJSON(ctx, c.GammaURL, "/markets/"+id, nil)
	}
	if slug := stringParam(params, "slug"); slug != "" {
		if !reSafeSlug.MatchString(slug) {
			return nil, errors.New("invalid market slug")
		}
		return c.getJSON(ctx, c.GammaURL, "/markets/slug/"+url.PathEscape(slug), nil)
	}
	if cond := stringParam(params, "condition_id"); cond != "" {
		if !reHexCondID.MatchString(cond) {
			return nil, errors.New("invalid condition_id: expected 0x + 64 hex chars")
		}
		q := url.Values{}
		q.Set("condition_ids", cond)
		return c.getJSON(ctx, c.GammaURL, "/markets", q)
	}
	return nil, errors.New("market_id, slug, or condition_id is required")
}

func (c *MarketClient) getOrderbook(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	tokenID := stringParam(params, "token_id")
	if !reDigitsOnly.MatchString(tokenID) {
		return nil, errors.New("valid numeric token_id is required")
	}
	q := url.Values{}
	q.Set("token_id", tokenID)
	return c.getJSON(ctx, c.CLOBURL, "/book", q)
}

func (c *MarketClient) getMidpointSpread(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	tokenID := stringParam(params, "token_id")
	if !reDigitsOnly.MatchString(tokenID) {
		return nil, errors.New("valid numeric token_id is required")
	}
	q := url.Values{}
	q.Set("token_id", tokenID)
	mid, err := c.getJSON(ctx, c.CLOBURL, "/midpoint", q)
	if err != nil {
		return nil, err
	}
	spread, err := c.getJSON(ctx, c.CLOBURL, "/spread", q)
	if err != nil {
		return nil, err
	}
	last, err := c.getJSON(ctx, c.CLOBURL, "/last-trade-price", q)
	if err != nil {
		return nil, err
	}
	combined := map[string]json.RawMessage{
		"midpoint":         mid,
		"spread":           spread,
		"last_trade_price": last,
	}
	return json.Marshal(combined)
}

func (c *MarketClient) getPriceHistory(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	market := stringParam(params, "token_id")
	if market == "" {
		market = stringParam(params, "market")
	}
	if !reDigitsOnly.MatchString(market) {
		return nil, errors.New("valid numeric token_id (or market) is required")
	}
	q := url.Values{}
	q.Set("market", market)
	if interval := stringParam(params, "interval"); interval != "" {
		switch interval {
		case "1m", "1w", "1d", "6h", "1h", "max":
			q.Set("interval", interval)
		default:
			return nil, fmt.Errorf("invalid interval %q (allowed: 1m, 1h, 6h, 1d, 1w, max)", interval)
		}
	}
	if startTs := stringParam(params, "start_ts"); startTs != "" {
		if !reDigitsOnly.MatchString(startTs) {
			return nil, errors.New("invalid start_ts: unix seconds digits only")
		}
		q.Set("startTs", startTs)
	}
	if endTs := stringParam(params, "end_ts"); endTs != "" {
		if !reDigitsOnly.MatchString(endTs) {
			return nil, errors.New("invalid end_ts: unix seconds digits only")
		}
		q.Set("endTs", endTs)
	}
	if fidelity := intParam(params, "fidelity", 0, 1, 10080); fidelity > 0 {
		q.Set("fidelity", strconv.Itoa(fidelity))
	}
	return c.getJSON(ctx, c.CLOBURL, "/prices-history", q)
}

func (c *MarketClient) getPublicPositions(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	user := stringParam(params, "address")
	if user == "" {
		user = stringParam(params, "user")
	}
	if !reHexAddr.MatchString(user) {
		return nil, errors.New("valid EVM address (0x + 40 hex chars) is required")
	}
	q := url.Values{}
	q.Set("user", user)
	q.Set("limit", strconv.Itoa(intParam(params, "limit", 50, 1, 500)))
	q.Set("offset", strconv.Itoa(intParam(params, "offset", 0, 0, 10000)))
	return c.getJSON(ctx, c.DataURL, "/positions", q)
}

func stringParam(params map[string]any, key string) string {
	if params == nil {
		return ""
	}
	v, ok := params[key]
	if !ok || v == nil {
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

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
