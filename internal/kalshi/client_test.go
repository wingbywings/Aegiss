package kalshi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func testClientWithServers(t *testing.T, prodRead, prodTrade, demoRead, demoTrade http.HandlerFunc) *Client {
	t.Helper()
	var servers []*httptest.Server
	mk := func(h http.HandlerFunc) string {
		if h == nil {
			h = func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "unexpected request to "+r.URL.String(), http.StatusInternalServerError)
			}
		}
		s := httptest.NewServer(h)
		servers = append(servers, s)
		return s.URL + "/trade-api/v2"
	}
	c := &Client{
		ProdReadURL:  mk(prodRead),
		ProdTradeURL: mk(prodTrade),
		DemoReadURL:  mk(demoRead),
		DemoTradeURL: mk(demoTrade),
		HTTPClient:   &http.Client{Timeout: 5 * time.Second},
		Now:          func() time.Time { return time.UnixMilli(1700000000000) },
	}
	t.Cleanup(func() {
		for _, s := range servers {
			s.Close()
		}
	})
	return c
}

func testCred(t *testing.T, env string) *ParsedCredential {
	t.Helper()
	_, pemKey := generateTestEd25519PEM(t)
	raw, _ := json.Marshal(CredentialPayload{
		Env:           env,
		APIKeyID:      "key-" + env + "-123456",
		PrivateKeyPEM: pemKey,
	})
	c, err := ParseCredentialPayload(raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Clear)
	return c
}

func TestReadTradeHostSeparationAndDemoRouting(t *testing.T) {
	var demoReadCalls, demoTradeCalls atomic.Int32
	c := testClientWithServers(t,
		nil,
		nil,
		func(w http.ResponseWriter, r *http.Request) {
			demoReadCalls.Add(1)
			if r.Method != http.MethodGet {
				t.Errorf("expected GET on demo read host, got %s", r.Method)
			}
			if r.Header.Get("KALSHI-ACCESS-KEY") == "" || r.Header.Get("KALSHI-ACCESS-SIGNATURE") == "" {
				t.Errorf("missing auth headers on private read")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"balance": 25000})
		},
		func(w http.ResponseWriter, r *http.Request) {
			demoTradeCalls.Add(1)
			if r.URL.Path != "/trade-api/v2/portfolio/events/orders" {
				t.Errorf("expected V2 order path, got %s", r.URL.Path)
			}
			if r.Method != http.MethodPost {
				t.Errorf("expected POST on demo trade host, got %s", r.Method)
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["side"] != "ask" || body["price"] != "0.6000" || body["count"] != "5.00" {
				t.Errorf("unexpected V2 normalized body: %+v", body)
			}
			if body["client_order_id"] == "" {
				t.Errorf("expected auto-generated client_order_id")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"order": map[string]any{"order_id": "ord-demo-1"}})
		},
	)

	cred := testCred(t, EnvDemo)
	if _, err := c.CallPortfolio(context.Background(), cred, "get_balance", nil); err != nil {
		t.Fatalf("get_balance: %v", err)
	}
	_, orderID, err := c.CallTrade(context.Background(), cred, "place_order", map[string]any{
		"ticker":  "KXTEST-26DEC",
		"outcome": "no",
		"action":  "buy",
		"price":   0.40,
		"count":   5,
	})
	if err != nil {
		t.Fatalf("place_order: %v", err)
	}
	if orderID != "ord-demo-1" {
		t.Fatalf("expected ord-demo-1, got %q", orderID)
	}
	if demoReadCalls.Load() != 1 || demoTradeCalls.Load() != 1 {
		t.Fatalf("unexpected host call counts: read=%d trade=%d", demoReadCalls.Load(), demoTradeCalls.Load())
	}
}

func TestOrderbookDerivationAndCandlesticksResolution(t *testing.T) {
	c := testClientWithServers(t,
		func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/trade-api/v2/markets/KXBTC-1/orderbook":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"orderbook_fp": map[string]any{
						"yes_dollars": [][2]string{{"0.4500", "10.00"}, {"0.4000", "20.00"}},
						"no_dollars":  [][2]string{{"0.5000", "15.00"}, {"0.4800", "30.00"}},
					},
				})
			case "/trade-api/v2/markets/KXBTC-1":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"market": map[string]any{"ticker": "KXBTC-1", "event_ticker": "KXBTC-EVT"},
				})
			case "/trade-api/v2/events/KXBTC-EVT":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"event": map[string]any{"event_ticker": "KXBTC-EVT", "series_ticker": "KXBTC"},
				})
			case "/trade-api/v2/series/KXBTC/markets/KXBTC-1/candlesticks":
				_ = json.NewEncoder(w).Encode(map[string]any{"candlesticks": []any{map[string]any{"end_period_ts": 1700000000}}})
			case "/trade-api/v2/markets":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"markets": []map[string]any{
						{"ticker": "KXBTC-1", "title": "Bitcoin above 100k?"},
						{"ticker": "KXETH-1", "title": "Ethereum above 5k?"},
					},
				})
			default:
				http.NotFound(w, r)
			}
		},
		nil, nil, nil,
	)

	obRaw, err := c.CallMarket(context.Background(), EnvProd, "get_orderbook", map[string]any{"ticker": "KXBTC-1"})
	if err != nil {
		t.Fatalf("get_orderbook: %v", err)
	}
	var ob struct {
		Derived DerivedOrderbook `json:"derived"`
	}
	if err := json.Unmarshal(obRaw, &ob); err != nil {
		t.Fatal(err)
	}
	if ob.Derived.BestYesBid != "0.4500" || ob.Derived.BestYesAsk != "0.5000" || ob.Derived.YesMidpoint != "0.4750" || ob.Derived.YesSpread != "0.0500" {
		t.Fatalf("unexpected derived orderbook: %+v", ob.Derived)
	}

	csRaw, err := c.CallMarket(context.Background(), EnvProd, "get_candlesticks", map[string]any{
		"ticker":          "KXBTC-1",
		"period_interval": 60,
		"start_ts":        "1699900000",
		"end_ts":          "1700000000",
	})
	if err != nil || !strings.Contains(string(csRaw), "candlesticks") {
		t.Fatalf("get_candlesticks failed: raw=%s err=%v", string(csRaw), err)
	}

	searchRaw, err := c.CallMarket(context.Background(), EnvProd, "search_markets", map[string]any{"query": "bitcoin"})
	if err != nil {
		t.Fatalf("search_markets: %v", err)
	}
	var sr struct {
		MatchedCount int `json:"matched_count"`
	}
	_ = json.Unmarshal(searchRaw, &sr)
	if sr.MatchedCount != 1 {
		t.Fatalf("expected 1 match for bitcoin, got %d (%s)", sr.MatchedCount, string(searchRaw))
	}
}

func TestPreviewOrderAndTradeActions(t *testing.T) {
	var paths []string
	c := testClientWithServers(t,
		nil, nil,
		func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/trade-api/v2/markets/M1/orderbook":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"orderbook_fp": map[string]any{
						"no_dollars": [][2]string{{"0.4500", "5.00"}}, // implies YES ask @ 0.5500
					},
				})
			case "/trade-api/v2/portfolio/balance":
				_ = json.NewEncoder(w).Encode(map[string]any{"balance": 5000}) // $50.00
			default:
				http.NotFound(w, r)
			}
		},
		func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.Method+" "+r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		},
	)
	cred := testCred(t, EnvDemo)
	prevRaw, err := c.CallPortfolio(context.Background(), cred, "preview_order", map[string]any{
		"ticker":  "M1",
		"outcome": "yes",
		"action":  "buy",
		"price":   0.56,
		"count":   10,
	})
	if err != nil {
		t.Fatalf("preview_order: %v", err)
	}
	var prev map[string]any
	_ = json.Unmarshal(prevRaw, &prev)
	if prev["sufficient_balance"] != true || prev["immediate_fillable_count"] != "5.00" || prev["will_rest_on_book_approx"] != true {
		t.Fatalf("unexpected preview: %+v", prev)
	}

	_, _, err = c.CallTrade(context.Background(), cred, "amend_order", map[string]any{"order_id": "o1", "price": 0.52, "count": 8})
	if err != nil {
		t.Fatalf("amend_order: %v", err)
	}
	_, _, err = c.CallTrade(context.Background(), cred, "decrease_order", map[string]any{"order_id": "o1", "reduce_by": 2})
	if err != nil {
		t.Fatalf("decrease_order: %v", err)
	}
	_, _, err = c.CallTrade(context.Background(), cred, "cancel_order", map[string]any{"order_id": "o1"})
	if err != nil {
		t.Fatalf("cancel_order: %v", err)
	}
	_, _, err = c.CallTrade(context.Background(), cred, "cancel_all_orders", nil)
	if err != nil {
		t.Fatalf("cancel_all_orders: %v", err)
	}
	expected := []string{
		"POST /trade-api/v2/portfolio/events/orders/o1/amend",
		"POST /trade-api/v2/portfolio/events/orders/o1/decrease",
		"DELETE /trade-api/v2/portfolio/events/orders/o1",
		"DELETE /trade-api/v2/portfolio/events/orders",
	}
	if len(paths) != len(expected) {
		t.Fatalf("unexpected trade paths: %v", paths)
	}
	for i := range expected {
		if paths[i] != expected[i] {
			t.Fatalf("paths[%d] = %q, want %q", i, paths[i], expected[i])
		}
	}
}

func TestGetRetries429(t *testing.T) {
	var attempts atomic.Int32
	c := testClientWithServers(t,
		func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) == 1 {
				w.Header().Set("Retry-After", "0")
				http.Error(w, "rate limited", http.StatusTooManyRequests)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"exchange_active": true})
		},
		nil, nil, nil,
	)
	raw, err := c.CallMarket(context.Background(), EnvProd, "get_exchange_status", nil)
	if err != nil || !strings.Contains(string(raw), "exchange_active") || attempts.Load() != 2 {
		t.Fatalf("expected 429 retry success on attempt 2, got attempts=%d err=%v raw=%s", attempts.Load(), err, string(raw))
	}
}

func TestMarketToolReceiptCapture(t *testing.T) {
	c := testClientWithServers(t,
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/trade-api/v2/exchange/status" {
				_ = json.NewEncoder(w).Encode(map[string]any{"exchange_active": true})
				return
			}
			http.Error(w, "not found", http.StatusNotFound)
		},
		nil, nil, nil,
	)
	var obs toolreceipt.Result
	_, err := c.CallMarket(toolreceipt.Capture(context.Background(), &obs), EnvProd, "get_exchange_status", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if obs.HTTPStatus == nil || *obs.HTTPStatus != 200 || obs.Target == "" || obs.RequestTarget == "" || obs.Digest == "" || obs.Size == 0 {
		t.Fatalf("incomplete receipt on 200: %+v", obs)
	}

	var failObs toolreceipt.Result
	_, err = c.CallMarket(toolreceipt.Capture(context.Background(), &failObs), EnvProd, "get_market", map[string]any{"ticker": "MISSING"})
	if err == nil {
		t.Fatal("expected error on 404")
	}
	if failObs.HTTPStatus == nil || *failObs.HTTPStatus != 404 || failObs.Target == "" {
		t.Fatalf("incomplete receipt on 404: %+v", failObs)
	}
}

func TestV2RequiredFieldsAndBatchReconciliation(t *testing.T) {
	params := map[string]any{"ticker": "TEST-1", "side": "bid", "price": 0.4, "count": 2, "expiration_time": 1800000000, "client_order_id": "stable"}
	norm, err := normalizeOrderParams(params, true)
	if err != nil || norm.Payload["time_in_force"] != "good_till_canceled" || norm.Payload["self_trade_prevention_type"] != "taker_at_cross" || norm.Payload["expiration_time"] != int64(1800000000) || norm.Payload["client_order_id"] != "stable" {
		t.Fatalf("%+v %v", norm, err)
	}
	params["time_in_force"] = "immediate_or_cancel"
	if _, err := normalizeOrderParams(params, true); err == nil {
		t.Fatal("IOC with expiration")
	}
	if err := batchError(json.RawMessage(`{"orders":[{"order_id":"a"},{"client_order_id":"b","error":{"code":"timeout"}}]}`), nil, 2); err == nil || !strings.Contains(err.Error(), "client_order_id=b") {
		t.Fatal(err)
	}
	if err := batchError(json.RawMessage(`{"orders":[{"order_id":"a"}]}`), nil, 1); err != nil {
		t.Fatal(err)
	}
}

func TestLargeReadShrinksPage(t *testing.T) {
	c := testClientWithServers(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") == "2" {
			w.Write(make([]byte, maxResponseBytes+1))
			return
		}
		if r.URL.Query().Get("limit") != "1" || r.URL.Query().Get("cursor") != "next" {
			t.Error(r.URL)
		}
		w.Write([]byte(`{"markets":[{"ticker":"TEST"}],"cursor":"end"}`))
	}, nil, nil, nil)
	got, err := c.CallMarket(context.Background(), EnvProd, "search_markets", map[string]any{"limit": 2, "cursor": "next"})
	if err != nil || !strings.Contains(string(got), "TEST") {
		t.Fatalf("%s %v", got, err)
	}
}

func TestTransferShardAndValidation(t *testing.T) {
	var gotPath, gotMethod string
	var gotBody map[string]any
	c := testClientWithServers(t,
		nil, nil, nil,
		func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		},
	)
	cred := testCred(t, EnvDemo)
	raw, transferID, err := c.CallTrade(context.Background(), cred, "transfer_shard", map[string]any{
		"source_exchange_shard":      0,
		"destination_exchange_shard": 2,
		"amount_usd":                 1.25,
	})
	if err != nil {
		t.Fatalf("transfer_shard failed: %v %s", err, raw)
	}
	if gotMethod != http.MethodPost || gotPath != "/trade-api/v2/portfolio/intra_exchange_instance_transfer" {
		t.Fatalf("unexpected request: %s %s", gotMethod, gotPath)
	}
	if gotBody["amount"] != float64(12500) {
		t.Fatalf("expected amount=12500 centicents, got %#v", gotBody["amount"])
	}
	if gotBody["source_exchange_shard"] != float64(0) || gotBody["destination_exchange_shard"] != float64(2) {
		t.Fatalf("unexpected shards: %+v", gotBody)
	}
	if transferID == "" || gotBody["client_transfer_id"] != transferID {
		t.Fatalf("expected auto-generated client_transfer_id, got id=%q body=%+v", transferID, gotBody)
	}

	invalidCases := []map[string]any{
		{"source_exchange_shard": 0, "destination_exchange_shard": 0, "amount_usd": 1},
		{"source_exchange_shard": -1, "destination_exchange_shard": 2, "amount_usd": 1},
		{"source_exchange_shard": 0, "destination_exchange_shard": 2, "amount_usd": 1, "amount_centicents": 10000},
		{"source_exchange_shard": 0, "destination_exchange_shard": 2, "amount_usd": 0},
		{"source_exchange_shard": 0, "destination_exchange_shard": 2},
	}
	for i, tc := range invalidCases {
		if _, _, err := c.CallTrade(context.Background(), cred, "transfer_shard", tc); err == nil {
			t.Fatalf("case %d expected error for %+v", i, tc)
		}
	}
}

func TestPreviewOrderShardAwareness(t *testing.T) {
	shard2Balance := "0.0000"
	c := testClientWithServers(t,
		nil, nil,
		func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/trade-api/v2/markets/KXBTCD-1/orderbook":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"orderbook_fp": map[string]any{
						"no_dollars": [][2]string{{"0.4500", "5.00"}},
					},
				})
			case "/trade-api/v2/markets/KXBTCD-1":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"market": map[string]any{
						"ticker":         "KXBTCD-1",
						"exchange_index": 2,
						"status":         "active",
					},
				})
			case "/trade-api/v2/portfolio/balance":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"balance":         1001,
					"balance_dollars": "10.0115",
					"balance_breakdown": []map[string]any{
						{"exchange_index": 0, "balance": "10.0115"},
						{"exchange_index": 2, "balance": shard2Balance},
					},
				})
			default:
				http.NotFound(w, r)
			}
		},
		nil,
	)
	cred := testCred(t, EnvDemo)
	prevRaw, err := c.CallPortfolio(context.Background(), cred, "preview_order", map[string]any{
		"ticker":  "KXBTCD-1",
		"outcome": "yes",
		"action":  "buy",
		"price":   0.50,
		"count":   2,
	})
	if err != nil {
		t.Fatalf("preview_order failed: %v", err)
	}
	var prev map[string]any
	_ = json.Unmarshal(prevRaw, &prev)
	if prev["market_exchange_index"] != float64(2) || prev["market_status"] != "active" {
		t.Fatalf("missing market metadata: %+v", prev)
	}
	if prev["shard_balance_usd"] != float64(0) || prev["total_balance_usd"] != 10.0115 {
		t.Fatalf("unexpected balances: %+v", prev)
	}
	if prev["sufficient_balance"] != false || prev["sufficient_shard_balance"] != false || prev["needs_shard_transfer"] != true {
		t.Fatalf("expected shard transfer required: %+v", prev)
	}
	if hint, _ := prev["shard_transfer_hint"].(string); !strings.Contains(hint, "transfer_shard") {
		t.Fatalf("expected transfer_shard hint, got %+v", prev["shard_transfer_hint"])
	}

	shard2Balance = "5.0000"
	prevRaw2, err := c.CallPortfolio(context.Background(), cred, "preview_order", map[string]any{
		"ticker":  "KXBTCD-1",
		"outcome": "yes",
		"action":  "buy",
		"price":   0.50,
		"count":   2,
	})
	if err != nil {
		t.Fatalf("preview_order (funded) failed: %v", err)
	}
	var prev2 map[string]any
	_ = json.Unmarshal(prevRaw2, &prev2)
	if prev2["sufficient_balance"] != true || prev2["sufficient_shard_balance"] != true || prev2["needs_shard_transfer"] != false {
		t.Fatalf("expected shard balance sufficient: %+v", prev2)
	}
}
