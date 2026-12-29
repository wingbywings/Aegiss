package kalshi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/permission"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/wallet"
)

type fakeResolver struct {
	accounts []AccountSummary
	secrets  map[int64][]byte
}

func (f *fakeResolver) ListKalshiAccounts(context.Context, int64) ([]AccountSummary, error) {
	return f.accounts, nil
}

func (f *fakeResolver) ResolveKalshiCredential(_ context.Context, _, id, _ int64) (*credential.Secret, error) {
	return credential.FromSettings(string(f.secrets[id])), nil
}

func makeFakeAccount(t *testing.T, id int64, name, env, keyID string) (AccountSummary, []byte) {
	t.Helper()
	_, pemKey := generateTestEd25519PEM(t)
	raw, _ := json.Marshal(CredentialPayload{
		Env:           env,
		APIKeyID:      keyID,
		PrivateKeyPEM: pemKey,
	})
	return AccountSummary{ID: id, Name: name, Version: 1}, raw
}

func TestMultiAccountAmbiguityAndAudit(t *testing.T) {
	a1, s1 := makeFakeAccount(t, 1, "kalshi-demo", EnvDemo, "demo-secret-key-1111")
	a2, s2 := makeFakeAccount(t, 2, "kalshi-prod", EnvProd, "prod-secret-key-2222")
	res := &fakeResolver{
		accounts: []AccountSummary{a1, a2},
		secrets:  map[int64][]byte{1: s1, 2: s2},
	}

	client := testClientWithServers(t,
		nil, nil,
		func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"balance": 12345})
		},
		func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"order": map[string]any{"order_id": "demo-ord-99"}})
		},
	)

	dataDir := t.TempDir()
	cfg := ToolConfig{
		ProjectID: 7,
		DataDir:   dataDir,
		Client:    client,
		Resolver:  res,
	}

	pt := NewPortfolioTool(cfg)
	// list_accounts returns redacted metadata only.
	out, err := pt.Call(context.Background(), json.RawMessage(`{"action":"list_accounts"}`), nil)
	if err != nil || out.IsError {
		t.Fatalf("list_accounts failed: %v %+v", err, out)
	}
	rawOut, _ := json.Marshal(out)
	if strings.Contains(string(rawOut), "demo-secret-key-1111") || strings.Contains(string(rawOut), "BEGIN PRIVATE KEY") {
		t.Fatalf("list_accounts leaked secret: %s", string(rawOut))
	}

	// Missing account with 2 configured accounts must fail loudly.
	out, _ = pt.Call(context.Background(), json.RawMessage(`{"action":"get_balance"}`), nil)
	rawOut, _ = json.Marshal(out)
	if !out.IsError || !strings.Contains(string(rawOut), "multiple kalshi accounts") {
		t.Fatalf("expected ambiguity error, got: %s", string(rawOut))
	}

	// Explicit demo account succeeds.
	out, _ = pt.Call(context.Background(), json.RawMessage(`{"action":"get_balance","account":"kalshi-demo"}`), nil)
	rawOut, _ = json.Marshal(out)
	if out.IsError || !strings.Contains(string(rawOut), "12345") {
		t.Fatalf("expected demo balance, got: %s", string(rawOut))
	}

	// Trade tool approval prompt explicitly displays [KALSHI DEMO] and normalized params.
	tt := NewTradeTool(cfg)
	tradeInput := json.RawMessage(`{"action":"place_order","account":"kalshi-demo","params":{"ticker":"KXDEMO-1","outcome":"yes","action":"buy","price":0.55,"count":10}}`)
	dec := tt.CheckPermissions(context.Background(), tradeInput, permission.Context{})
	if dec.Behavior != permission.Ask || !strings.Contains(dec.Message, "[KALSHI DEMO]") || !strings.Contains(dec.Message, "max_cost=$5.50") {
		t.Fatalf("unexpected approval decision: %+v", dec)
	}

	// Executing trade writes kalshi_place_order audit record.
	out, _ = tt.Call(context.Background(), tradeInput, nil)
	rawOut, _ = json.Marshal(out)
	if out.IsError || !strings.Contains(string(rawOut), "demo-ord-99") {
		t.Fatalf("trade run failed: %s", string(rawOut))
	}

	store := wallet.NewAuditStore(dataDir, 0)
	page, err := store.Query(7, wallet.AuditFilter{Action: "kalshi_place_order"})
	if err != nil || page.Total != 1 {
		t.Fatalf("expected 1 audit record for kalshi_place_order, got total=%d err=%v", page.Total, err)
	}
	ev := page.Items[0]
	if ev.OrderID != "demo-ord-99" || ev.Chain != "kalshi-demo" || ev.Source != "kalshi" {
		t.Fatalf("unexpected audit event: %+v", ev)
	}
}

func TestTurboRevokedBetweenCheckAndCall(t *testing.T) {
	enabled := true
	tool := NewTradeTool(ToolConfig{TurboCheck: func() bool { return enabled }})
	raw := json.RawMessage(`{"action":"cancel_order","params":{"order_id":"demo"}}`)
	ctx := context.Background()
	if tool.CheckPermissions(ctx, raw, permission.Context{}).Behavior != permission.Allow {
		t.Fatal("expected Turbo")
	}
	enabled = false
	if tool.CheckPermissions(ctx, raw, permission.Context{}).Behavior != permission.Ask {
		t.Fatal("expected approval")
	}
	out, _ := tool.Call(ctx, raw, nil)
	data, _ := json.Marshal(out)
	if !out.IsError || !strings.Contains(string(data), "Turbo") {
		t.Fatalf("expected revocation, got %s", data)
	}
}

type revokingResolver struct {
	*fakeResolver
	revoke func()
}

func (r revokingResolver) ResolveKalshiCredential(ctx context.Context, projectID, id, version int64) (*credential.Secret, error) {
	secret, err := r.fakeResolver.ResolveKalshiCredential(ctx, projectID, id, version)
	r.revoke()
	return secret, err
}

func TestRecheckAfterAccountResolution(t *testing.T) {
	account, secret := makeFakeAccount(t, 1, "demo", EnvDemo, "mock-credential")
	for _, kind := range []string{"Turbo", "skill"} {
		t.Run(kind, func(t *testing.T) {
			enabled := true
			cfg := ToolConfig{ProjectID: 7, DataDir: t.TempDir(), TurboMode: true,
				Resolver:   revokingResolver{&fakeResolver{accounts: []AccountSummary{account}, secrets: map[int64][]byte{1: secret}}, func() { enabled = false }},
				Client:     testClientWithServers(t, nil, nil, nil, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected trade") }),
				Allowed:    func(context.Context) bool { return enabled || kind != "skill" },
				TurboCheck: func() bool { return enabled || kind != "Turbo" }}
			out, _ := NewTradeTool(cfg).Call(context.Background(), json.RawMessage(`{"action":"cancel_order","account":"demo","params":{"order_id":"demo"}}`), nil)
			data, _ := json.Marshal(out)
			if enabled || !out.IsError || !strings.Contains(string(data), "revoked") {
				t.Fatalf("expected revocation after resolution, got %s", data)
			}
		})
	}
}

func TestBatchOrderApprovalSummary(t *testing.T) {
	a1, s1 := makeFakeAccount(t, 1, "kalshi-demo", EnvDemo, "demo-secret-key-1111")
	res := &fakeResolver{accounts: []AccountSummary{a1}, secrets: map[int64][]byte{1: s1}}
	tt := NewTradeTool(ToolConfig{ProjectID: 7, DataDir: t.TempDir(), Resolver: res})
	batch := json.RawMessage(`{"action":"batch_place_orders","account":"kalshi-demo","params":{"orders":[
		{"ticker":"KXBTC-1","outcome":"yes","action":"buy","price":0.40,"count":5},
		{"ticker":"KXETH-1","outcome":"no","action":"buy","price":0.60,"count":10}
	]}}`)
	dec := tt.CheckPermissions(context.Background(), batch, permission.Context{})
	if dec.Behavior != permission.Ask || !strings.Contains(dec.Message, "orders=2") || !strings.Contains(dec.Message, "total_max_cost=$8.00") || !strings.Contains(dec.Message, "KXBTC-1") || !strings.Contains(dec.Message, "KXETH-1") {
		t.Fatalf("unexpected batch approval summary: %+v", dec)
	}
}

func TestTransferShardApprovalAndAudit(t *testing.T) {
	a1, s1 := makeFakeAccount(t, 1, "kalshi-demo", EnvDemo, "demo-secret-key-1111")
	res := &fakeResolver{
		accounts: []AccountSummary{a1},
		secrets:  map[int64][]byte{1: s1},
	}
	client := testClientWithServers(t,
		nil, nil, nil,
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/trade-api/v2/portfolio/intra_exchange_instance_transfer" {
				t.Errorf("unexpected path: %s", r.URL.Path)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		},
	)
	dataDir := t.TempDir()
	tt := NewTradeTool(ToolConfig{ProjectID: 7, DataDir: dataDir, Client: client, Resolver: res})
	raw := json.RawMessage(`{"action":"transfer_shard","account":"kalshi-demo","params":{"source_exchange_shard":0,"destination_exchange_shard":2,"amount_usd":2.5,"client_transfer_id":"txfer-demo-01"}}`)
	dec := tt.CheckPermissions(context.Background(), raw, permission.Context{})
	if dec.Behavior != permission.Ask || !strings.Contains(dec.Message, "[KALSHI DEMO]") || !strings.Contains(dec.Message, "shard=0->2") || !strings.Contains(dec.Message, "amount=$2.50 (25000 centicents)") {
		t.Fatalf("unexpected transfer approval decision: %+v", dec)
	}

	out, err := tt.Call(context.Background(), raw, nil)
	if err != nil || out.IsError {
		t.Fatalf("transfer_shard call failed: %v %+v", err, out)
	}
	store := wallet.NewAuditStore(dataDir, 0)
	page, err := store.Query(7, wallet.AuditFilter{Action: "kalshi_transfer_shard"})
	if err != nil || page.Total != 1 {
		t.Fatalf("expected 1 kalshi_transfer_shard audit record, got total=%d err=%v", page.Total, err)
	}
	if page.Items[0].OrderID != "txfer-demo-01" {
		t.Fatalf("expected OrderID=txfer-demo-01, got %q", page.Items[0].OrderID)
	}
}
