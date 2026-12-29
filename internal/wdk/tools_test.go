package wdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/permission"
)

func TestExtractRunnerError(t *testing.T) {
	secret := "0x" + strings.Repeat("e", 64)
	if got := extractRunnerError(`{"error":"Invalid data"}`+"\n", false, errors.New("exit status 1")); got != "Invalid data" {
		t.Fatalf("got %q, want Invalid data", got)
	}
	if got := extractRunnerError(`{"error":"bad private_key=`+secret+`"}`, false, nil); strings.Contains(got, secret) || !strings.Contains(got, "REDACTED") {
		t.Fatalf("secret leaked or not redacted: %q", got)
	}
	if got := extractRunnerError("", true, errors.New("timeout")); !strings.Contains(got, "timed out") {
		t.Fatalf("got %q, want timeout message", got)
	}
	if got := extractRunnerError("plain crash "+secret, false, nil); strings.Contains(got, secret) || !strings.Contains(got, "plain crash") {
		t.Fatalf("got %q", got)
	}
	if got := extractRunnerError("", false, errors.New("docker failure")); got != "docker failure" {
		t.Fatalf("got %q, want docker failure", got)
	}
}

func TestWDKCapabilities(t *testing.T) {
	ctx := context.Background()
	granted := true
	turbo := false
	calls := 0
	cfg := ToolConfig{
		Allowed:    func(context.Context) bool { return granted },
		TurboCheck: func() bool { return turbo },
		Runner: func(_ context.Context, req RunnerRequest) (json.RawMessage, error) {
			calls++
			if req.Mode != TradeToolName || req.Action != "swap" {
				t.Fatal(req)
			}
			return json.RawMessage(`{"ok":true}`), nil
		},
	}
	trade := NewTradeTool(cfg)
	wallet := NewWalletTool(cfg)
	raw := json.RawMessage(`{"action":"swap","wallet_alias":"mock"}`)
	walletRaw := json.RawMessage(`{"action":"send-tx","wallet_alias":"mock"}`)
	if trade.CheckPermissions(ctx, raw, permission.Context{}).Behavior != permission.Ask {
		t.Fatal("missing approval")
	}
	if wallet.CheckPermissions(ctx, walletRaw, permission.Context{}).Behavior != permission.Ask {
		t.Fatal("wallet missing approval when turbo off")
	}
	turbo = true
	if trade.CheckPermissions(ctx, raw, permission.Context{}).Behavior != permission.Allow {
		t.Fatal("turbo did not update")
	}
	if wallet.CheckPermissions(ctx, walletRaw, permission.Context{}).Behavior != permission.Allow {
		t.Fatal("turbo did not allow wdk_wallet")
	}
	if desc := NewWalletTool(cfg).Description(); !strings.Contains(desc, "Turbo") {
		t.Fatalf("expected Turbo mention in wdk_wallet description, got: %s", desc)
	}
	if desc := NewTradeTool(cfg).Description(); !strings.Contains(desc, "Turbo") {
		t.Fatalf("expected Turbo mention in wdk_trade description, got: %s", desc)
	}
	if r, _ := NewMarketTool(cfg).Call(ctx, raw, nil); !r.IsError {
		t.Fatal("market escaped")
	}
	if r, _ := NewPortfolioTool(cfg).Call(ctx, raw, nil); !r.IsError {
		t.Fatal("portfolio escaped")
	}
	if r, _ := trade.Call(ctx, raw, nil); r.IsError {
		t.Fatal(r)
	}
	granted = false
	if r, _ := trade.Call(ctx, raw, nil); !r.IsError || calls != 1 {
		t.Fatal("revocation failed")
	}
	if !IsDefaultOff(WalletToolName) || !IsDefaultOff(PortfolioToolName) || !IsDefaultOff(TradeToolName) || IsDefaultOff(MarketToolName) {
		t.Fatal("unexpected defaults")
	}
}

func TestWDKRevokedTurbo(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		raw  json.RawMessage
	}{
		{name: "wdk_trade", raw: json.RawMessage(`{"action":"transfer","wallet_alias":"mock"}`)},
		{name: "wdk_wallet", raw: json.RawMessage(`{"action":"send-tx","wallet_alias":"mock"}`)},
	}
	for _, tc := range cases {
		for _, revokeOnUse := range []bool{false, true} {
			t.Run(tc.name, func(t *testing.T) {
				turbo := true
				cfg := ToolConfig{
					TurboCheck: func() bool { return turbo },
					Allowed:    func(context.Context) bool { return true },
					OnUse:      func() { turbo = false },
					Runner: func(context.Context, RunnerRequest) (json.RawMessage, error) {
						t.Fatal("revoked request reached signer")
						return nil, nil
					},
				}
				tool := NewTradeTool(cfg)
				if tc.name == WalletToolName {
					tool = NewWalletTool(cfg)
				}
				if tool.CheckPermissions(ctx, tc.raw, permission.Context{}).Behavior != permission.Allow {
					t.Fatal("turbo disabled")
				}
				turbo = revokeOnUse
				if r, _ := tool.Call(ctx, tc.raw, nil); !r.IsError {
					t.Fatal("revoked turbo accepted")
				}
			})
		}
	}
}

func TestExtractJSONObjectAndRPCEnv(t *testing.T) {
	raw := "DeprecationWarning: beta SDK\n{\"tx_hash\":\"0xabc\",\"state\":\"in_transit\"}\n"
	payload, ok := extractJSONObject(raw)
	if !ok {
		t.Fatal("expected trailing JSON object extracted")
	}
	var out map[string]string
	if err := json.Unmarshal(payload, &out); err != nil || out["tx_hash"] != "0xabc" {
		t.Fatalf("unexpected payload %s err=%v", payload, err)
	}
	if _, ok := extractJSONObject("plain warning without json"); ok {
		t.Fatal("expected non-JSON rejected")
	}

	t.Setenv("WDK_RPC_ETH", "https://eth.example.com/v1")
	t.Setenv("WDK_RPC_BASE", "http://127.0.0.1:8545")
	t.Setenv("WDK_RPC_ARBITRUM", "http://insecure.example.com:8545")
	t.Setenv("WDK_RPC_OPTIMISM", "")
	t.Setenv("WDK_RPC_POLYGON", "ws://polygon.example.com")
	t.Setenv("WDK_RPC_BSC", "http://localhost:8546")
	env := wdkRPCEnv()
	want := map[string]bool{
		"WDK_RPC_ETH=https://eth.example.com/v1": true,
		"WDK_RPC_BASE=http://127.0.0.1:8545":     true,
		"WDK_RPC_BSC=http://localhost:8546":      true,
	}
	if len(env) != len(want) {
		t.Fatalf("got env=%v, want %v", env, want)
	}
	for _, entry := range env {
		if !want[entry] {
			t.Fatalf("unexpected env entry %q", entry)
		}
	}
}
