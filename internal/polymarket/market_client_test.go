package polymarket

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func TestMarketClientEndpoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/public-search":
			_ = json.NewEncoder(w).Encode(map[string]any{"query": r.URL.Query().Get("q"), "events": []any{}})
		case "/markets":
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"id": "123", "cond": r.URL.Query().Get("condition_ids")}})
		case "/events/slug/fed-cut":
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": "fed-cut"})
		case "/markets/99":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "99"})
		case "/book":
			_ = json.NewEncoder(w).Encode(map[string]any{"token_id": r.URL.Query().Get("token_id"), "bids": []any{}, "asks": []any{}})
		case "/midpoint":
			_ = json.NewEncoder(w).Encode(map[string]any{"mid": "0.52"})
		case "/spread":
			_ = json.NewEncoder(w).Encode(map[string]any{"spread": "0.02"})
		case "/last-trade-price":
			_ = json.NewEncoder(w).Encode(map[string]any{"price": "0.51"})
		case "/prices-history":
			_ = json.NewEncoder(w).Encode(map[string]any{"history": []any{}, "interval": r.URL.Query().Get("interval")})
		case "/positions":
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"user": r.URL.Query().Get("user")}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &MarketClient{
		GammaURL:   srv.URL,
		CLOBURL:    srv.URL,
		DataURL:    srv.URL,
		HTTPClient: srv.Client(),
	}
	ctx := context.Background()

	cases := []struct {
		action string
		params map[string]any
		expect string
	}{
		{"search_markets", map[string]any{"query": "bitcoin"}, `"bitcoin"`},
		{"search_markets", map[string]any{"limit": 5}, `"123"`},
		{"get_event", map[string]any{"slug": "fed-cut"}, `"fed-cut"`},
		{"get_market", map[string]any{"market_id": "99"}, `"99"`},
		{"get_market", map[string]any{"condition_id": "0x" + strings.Repeat("a", 64)}, strings.Repeat("a", 64)},
		{"get_orderbook", map[string]any{"token_id": "123456"}, `"123456"`},
		{"get_midpoint_spread", map[string]any{"token_id": "123456"}, `"midpoint"`},
		{"get_price_history", map[string]any{"token_id": "123456", "interval": "1d"}, `"1d"`},
		{"get_public_positions", map[string]any{"address": "0x" + strings.Repeat("1", 40)}, strings.Repeat("1", 40)},
	}
	for _, tc := range cases {
		raw, err := client.Call(ctx, tc.action, tc.params)
		if err != nil {
			t.Fatalf("%s(%v) unexpected error: %v", tc.action, tc.params, err)
		}
		if !strings.Contains(string(raw), tc.expect) {
			t.Fatalf("%s output %s missing %s", tc.action, string(raw), tc.expect)
		}
	}
}

func TestMarketClientValidation(t *testing.T) {
	client := &MarketClient{GammaURL: "http://127.0.0.1:1", CLOBURL: "http://127.0.0.1:1", DataURL: "http://127.0.0.1:1"}
	ctx := context.Background()

	badCases := []struct {
		action string
		params map[string]any
	}{
		{"get_event", map[string]any{"slug": "../../etc/passwd"}},
		{"get_market", map[string]any{"condition_id": "not-hex"}},
		{"get_orderbook", map[string]any{"token_id": "abc"}},
		{"get_price_history", map[string]any{"token_id": "123", "interval": "bad"}},
		{"get_public_positions", map[string]any{"address": "0x123"}},
		{"place_limit_order", map[string]any{}},
	}
	for _, tc := range badCases {
		if _, err := client.Call(ctx, tc.action, tc.params); err == nil {
			t.Fatalf("expected validation error for %s(%v)", tc.action, tc.params)
		}
	}
}

func TestMarketClientReceiptCapture(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/markets/99" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "99"})
			return
		}
		http.Error(w, "limited", http.StatusTooManyRequests)
	}))
	defer srv.Close()

	client := &MarketClient{GammaURL: srv.URL, CLOBURL: srv.URL, DataURL: srv.URL, HTTPClient: srv.Client()}
	var obs toolreceipt.Result
	if _, err := client.Call(toolreceipt.Capture(context.Background(), &obs), "get_market", map[string]any{"market_id": "99"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if obs.HTTPStatus == nil || *obs.HTTPStatus != 200 || obs.Target == "" || obs.RequestTarget == "" || obs.Digest == "" || obs.Size == 0 {
		t.Fatalf("incomplete receipt on 200: %+v", obs)
	}

	var failObs toolreceipt.Result
	if _, err := client.Call(toolreceipt.Capture(context.Background(), &failObs), "get_market", map[string]any{"market_id": "404"}); err == nil {
		t.Fatal("expected error on 429")
	}
	if failObs.HTTPStatus == nil || *failObs.HTTPStatus != 429 || failObs.Target == "" {
		t.Fatalf("incomplete receipt on 429: %+v", failObs)
	}
}

func TestOversizedMarketPagePreservesOffset(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") == "4" {
			w.Write(make([]byte, maxMarketResponseBytes+1))
			return
		}
		if r.URL.Query().Get("limit") != "2" || r.URL.Query().Get("offset") != "6" {
			t.Error(r.URL)
		}
		w.Write([]byte(`[{"id":"market-7"},{"id":"market-8"}]`))
	}))
	defer srv.Close()
	c := NewMarketClient()
	c.GammaURL = srv.URL
	raw, err := c.Call(context.Background(), "search_markets", map[string]any{"limit": 4, "offset": 6})
	if err != nil || !strings.Contains(string(raw), "market-7") {
		t.Fatalf("%s %v", raw, err)
	}
}
