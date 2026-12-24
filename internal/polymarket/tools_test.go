package polymarket

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/permission"
	"github.com/wingbywings/Aegiss/internal/wallet"
)

func TestToolPermissionsAndModeIsolation(t *testing.T) {
	dataDir := t.TempDir()
	secretPK := "0x" + strings.Repeat("b", 64)

	var seenMode string
	mockRunner := func(_ context.Context, req RunnerRequest) (RunnerResponse, error) {
		seenMode = req.Mode
		if req.Action == "preview_order" {
			return RunnerResponse{
				OK:            true,
				Action:        req.Action,
				WalletAlias:   "pm-main",
				WalletAddress: "0x" + strings.Repeat("1", 40),
				Data:          json.RawMessage(`{"estimated_price":0.55}`),
			}, nil
		}
		return RunnerResponse{
			OK:            false,
			Action:        req.Action,
			WalletAlias:   "pm-main",
			WalletAddress: "0x" + strings.Repeat("1", 40),
			Error:         "failed with private_key=" + secretPK,
		}, nil
	}

	market := NewMarketTool(ToolConfig{ProjectID: 1, DataDir: dataDir})
	portfolio := NewPortfolioTool(ToolConfig{ProjectID: 1, DataDir: dataDir, Runner: mockRunner})
	trade := NewTradeTool(ToolConfig{ProjectID: 1, DataDir: dataDir, Runner: mockRunner})

	// Check permission decisions.
	if d := market.CheckPermissions(context.Background(), json.RawMessage(`{"action":"search_markets"}`), permission.Context{}); d.Behavior != permission.Allow {
		t.Fatalf("market permission = %v, want allow", d.Behavior)
	}
	if d := portfolio.CheckPermissions(context.Background(), json.RawMessage(`{"action":"get_my_positions"}`), permission.Context{}); d.Behavior != permission.Allow {
		t.Fatalf("portfolio permission = %v, want allow", d.Behavior)
	}
	if d := trade.CheckPermissions(context.Background(), json.RawMessage(`{"action":"place_limit_order","wallet_alias":"pm-main","params":{"token_id":"123","side":"BUY","price":0.5,"size":10}}`), permission.Context{}); d.Behavior != permission.Ask {
		t.Fatalf("trade permission = %v, want ask", d.Behavior)
	} else if !strings.Contains(d.Message, "place_limit_order") {
		t.Fatalf("trade approval prompt %q missing action name", d.Message)
	}

	// Portfolio rejects trade actions.
	res, err := portfolio.Call(context.Background(), json.RawMessage(`{"action":"place_limit_order"}`), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected portfolio tool to reject place_limit_order, got %+v", res)
	}

	// Portfolio passes mode=portfolio and succeeds.
	res, err = portfolio.Call(context.Background(), json.RawMessage(`{"action":"preview_order"}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("portfolio preview_order failed: res=%+v err=%v", res, err)
	}
	if seenMode != ModePortfolio {
		t.Fatalf("seenMode = %q, want %q", seenMode, ModePortfolio)
	}

	// Trade passes mode=trade and redacts secrets in errors + audit logs.
	res, err = trade.Call(context.Background(), json.RawMessage(`{"action":"cancel_order","params":{"order_id":"ord-1"}}`), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected error result")
	}
	if seenMode != ModeTrade {
		t.Fatalf("seenMode = %q, want %q", seenMode, ModeTrade)
	}
	rawOut, _ := json.Marshal(res)
	if strings.Contains(string(rawOut), secretPK) {
		t.Fatalf("tool output leaked secret: %s", string(rawOut))
	}

	// Verify audit store recorded pm_preview_order and pm_cancel_order with redaction.
	store := wallet.NewAuditStore(dataDir, 0)
	page, err := store.Query(1, wallet.AuditFilter{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("audit query failed: %v", err)
	}
	if page.Total != 2 {
		t.Fatalf("audit total = %d, want 2", page.Total)
	}
	for _, item := range page.Items {
		if strings.Contains(item.Error, secretPK) {
			t.Fatalf("audit error leaked secret: %s", item.Error)
		}
	}
}

func TestToolRevokedGuard(t *testing.T) {
	revoked := ToolConfig{
		Allowed: func(context.Context) bool { return false },
	}
	for _, tool := range []struct {
		name string
		call func() (bool, error)
	}{
		{"market", func() (bool, error) {
			r, err := NewMarketTool(revoked).Call(context.Background(), json.RawMessage(`{"action":"search_markets"}`), nil)
			return r.IsError, err
		}},
		{"portfolio", func() (bool, error) {
			r, err := NewPortfolioTool(revoked).Call(context.Background(), json.RawMessage(`{"action":"list_wallets"}`), nil)
			return r.IsError, err
		}},
		{"trade", func() (bool, error) {
			r, err := NewTradeTool(revoked).Call(context.Background(), json.RawMessage(`{"action":"cancel_all_orders"}`), nil)
			return r.IsError, err
		}},
	} {
		isErr, err := tool.call()
		if err != nil || !isErr {
			t.Fatalf("expected revoked %s tool to return IsError=true, got isErr=%v err=%v", tool.name, isErr, err)
		}
	}
}
