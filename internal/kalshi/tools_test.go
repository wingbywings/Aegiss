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
