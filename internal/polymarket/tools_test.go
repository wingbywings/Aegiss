package polymarket

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/permission"
	"github.com/wingbywings/Aegiss/internal/sandbox"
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

func TestPublicIdentifiersSurviveRedaction(t *testing.T) {
	id := "0x" + strings.Repeat("a", 64)
	raw, _ := json.Marshal(map[string]string{"conditionId": id, "order_id": id, "private_key": id, "message": id})
	got := redactResult(raw)
	if strings.Count(got, id) != 2 || !strings.Contains(got, "REDACTED") {
		t.Fatal(got)
	}
}

func TestRecheckBeforeRunnerDispatch(t *testing.T) {
	for _, kind := range []string{"Turbo", "skill"} {
		t.Run(kind, func(t *testing.T) {
			enabled := true
			cfg := ToolConfig{DataDir: t.TempDir(), ProjectID: 7, TurboMode: true, OnUse: func() { enabled = false },
				Runner: func(context.Context, RunnerRequest) (RunnerResponse, error) {
					t.Fatal("unexpected dispatch")
					return RunnerResponse{}, nil
				},
				Allowed:    func(context.Context) bool { return enabled || kind != "skill" },
				TurboCheck: func() bool { return enabled || kind != "Turbo" }}
			out, _ := NewTradeTool(cfg).Call(context.Background(), json.RawMessage(`{"action":"cancel_order","params":{"order_id":"demo"}}`), nil)
			data, _ := json.Marshal(out)
			if enabled || !out.IsError || !strings.Contains(string(data), "revoked") {
				t.Fatalf("expected revocation before dispatch, got %s", data)
			}
		})
	}
}

func TestParseDockerExecResult(t *testing.T) {
	secretPK := "0x" + strings.Repeat("c", 64)
	t.Run("preserves structured JSON error on nonzero exit and redacts secret", func(t *testing.T) {
		res := sandbox.ExecResult{
			ExitCode: 1,
			Err:      errors.New("exit status 1"),
			Output:   `{"ok":false,"action":"preview_order","error":"bad token private_key=` + secretPK + `"}` + "\n",
		}
		resp, err := parseDockerExecResult("preview_order", res)
		if err != nil {
			t.Fatalf("expected structured RunnerResponse, got err=%v", err)
		}
		if resp.OK || !strings.Contains(resp.Error, "bad token") {
			t.Fatalf("unexpected resp: %+v", resp)
		}
	})
	t.Run("includes redacted snippet for non-JSON stderr crash", func(t *testing.T) {
		res := sandbox.ExecResult{
			ExitCode: 1,
			Err:      errors.New("exit status 1"),
			Output:   "TypeError: boom private_key=" + secretPK,
		}
		_, err := parseDockerExecResult("preview_order", res)
		if err == nil || !strings.Contains(err.Error(), "TypeError: boom") || strings.Contains(err.Error(), secretPK) {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	t.Run("preserves error when output empty", func(t *testing.T) {
		res := sandbox.ExecResult{ExitCode: 1, Err: errors.New("exit status 1")}
		_, err := parseDockerExecResult("preview_order", res)
		if err == nil || !strings.Contains(err.Error(), "exit status 1") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	t.Run("timeout error", func(t *testing.T) {
		res := sandbox.ExecResult{TimedOut: true, Err: context.DeadlineExceeded}
		_, err := parseDockerExecResult("setup_approvals", res)
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestRunnerTimeoutForAction(t *testing.T) {
	for _, action := range []string{"setup_approvals", "fund_deposit_wallet", "withdraw_deposit_wallet", "wrap_pusd", "unwrap_pusd", "split", "merge", "redeem"} {
		if got := runnerTimeoutForAction(action); got != 180*time.Second {
			t.Fatalf("runnerTimeoutForAction(%q) = %v, want 180s", action, got)
		}
	}
	for _, action := range []string{"wallet_status", "approvals_status", "preview_order", "place_limit_order"} {
		if got := runnerTimeoutForAction(action); got != 60*time.Second {
			t.Fatalf("runnerTimeoutForAction(%q) = %v, want 60s", action, got)
		}
	}
}

type fakeRelayerResolver struct {
	cred *RelayerCredential
	err  error
}

func (f fakeRelayerResolver) ResolvePolymarketRelayer(context.Context, int64) (*RelayerCredential, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.cred == nil {
		return nil, nil
	}
	copy := *f.cred
	return &copy, nil
}

func TestParseRelayerCredentialPayloadAndRedaction(t *testing.T) {
	addr := "0x4b2B18ca720490839d1BCa2E5CfF3Eee745382B8"
	if got, err := ParseRelayerCredentialPayload([]byte(`{"api_key":"rel_secret_12345","address":"` + addr + `"}`)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	} else if got.APIKey != "rel_secret_12345" || got.Address != addr {
		t.Fatalf("unexpected parsed cred: %+v", got)
	}
	if got, err := ParseRelayerCredentialPayload([]byte(`{"api_key":"rel_secret_12345"}`)); err != nil || got.Address != "" {
		t.Fatalf("expected optional address allowed, got %+v err=%v", got, err)
	}
	for _, bad := range []string{
		``,
		`not-json`,
		`{"api_key":""}`,
		`{"api_key":"bad key with space"}`,
		`{"api_key":"rel_secret_12345","address":"not-an-address"}`,
	} {
		if _, err := ParseRelayerCredentialPayload([]byte(bad)); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}

	dataDir := t.TempDir()
	const relKey = "relayer-super-secret-xyz987"
	var seenKey, seenAddr string
	resp, err := ExecuteRunner(context.Background(), ToolConfig{
		ProjectID:       9,
		DataDir:         dataDir,
		RelayerResolver: fakeRelayerResolver{cred: &RelayerCredential{APIKey: relKey, Address: addr}},
		Runner: func(_ context.Context, req RunnerRequest) (RunnerResponse, error) {
			seenKey = req.RelayerAPIKey
			seenAddr = req.RelayerAPIKeyAddress
			return RunnerResponse{
				OK:     false,
				Action: req.Action,
				Error:  "relayer rejected key " + relKey,
				Data:   json.RawMessage(`{"echo":"` + relKey + `"}`),
			}, errors.New("transport failed with " + relKey)
		},
	}, RunnerRequest{Mode: ModeTrade, Action: "setup_approvals", Params: map[string]any{"scope": "all"}})
	if seenKey != relKey || seenAddr != addr {
		t.Fatalf("resolver did not inject relayer creds: key=%q addr=%q", seenKey, seenAddr)
	}
	if strings.Contains(resp.Error, relKey) || strings.Contains(string(resp.Data), relKey) || (err != nil && strings.Contains(err.Error(), relKey)) {
		t.Fatalf("relayer key leaked: resp.Error=%q resp.Data=%s err=%v", resp.Error, resp.Data, err)
	}
	store := wallet.NewAuditStore(dataDir, 0)
	page, qerr := store.Query(9, wallet.AuditFilter{Page: 1, PageSize: 10})
	if qerr != nil || page.Total != 1 {
		t.Fatalf("audit query failed: total=%d err=%v", page.Total, qerr)
	}
	if strings.Contains(page.Items[0].Error, relKey) {
		t.Fatalf("audit log leaked relayer key: %s", page.Items[0].Error)
	}
	rawParams, _ := json.Marshal(page.Items[0].Params)
	if strings.Contains(string(rawParams), relKey) {
		t.Fatalf("audit params leaked relayer key: %s", rawParams)
	}
}

func TestPublicTxHashesSurviveRedaction(t *testing.T) {
	txHash := "0x" + strings.Repeat("d", 64)
	raw, _ := json.Marshal(map[string]any{
		"tx_hash":   txHash,
		"tx_hashes": []string{txHash},
	})
	got := redactResult(raw)
	if strings.Count(got, txHash) != 2 {
		t.Fatalf("expected tx_hash and tx_hashes preserved, got %s", got)
	}
}

func TestTurboAllowsApprovalsAndWrap(t *testing.T) {
	turbo := true
	tool := NewTradeTool(ToolConfig{
		TurboMode:  true,
		TurboCheck: func() bool { return turbo },
		Runner: func(context.Context, RunnerRequest) (RunnerResponse, error) {
			t.Fatal("unexpected runner dispatch after revocation")
			return RunnerResponse{}, nil
		},
	})
	ctx := context.Background()
	cases := []string{
		`{"action":"setup_approvals","wallet_alias":"main"}`,
		`{"action":"wrap_pusd","wallet_alias":"main","params":{"asset":"0x2791Bca1f2de4661ED88A30C99A7a9449Aa84174","to":"0x1111111111111111111111111111111111111111","amount":"10"}}`,
		`{"action":"unwrap_pusd","wallet_alias":"main","params":{"asset":"0x2791Bca1f2de4661ED88A30C99A7a9449Aa84174","to":"0x1111111111111111111111111111111111111111","amount":"10"}}`,
	}
	for _, raw := range cases {
		dec := tool.CheckPermissions(ctx, json.RawMessage(raw), permission.Context{})
		if dec.Behavior != permission.Allow {
			t.Fatalf("expected Allow under Turbo for %s, got %+v", raw, dec)
		}
	}
	turbo = false
	for _, raw := range cases {
		dec := tool.CheckPermissions(ctx, json.RawMessage(raw), permission.Context{})
		if dec.Behavior != permission.Ask {
			t.Fatalf("expected Ask when Turbo disabled for %s, got %+v", raw, dec)
		}
		if strings.Contains(raw, `"asset"`) && (!strings.Contains(dec.Message, "asset=0x2791") || !strings.Contains(dec.Message, "to=0x1111")) {
			t.Fatalf("approval message missing asset/to details: %q", dec.Message)
		}
		out, _ := tool.Call(ctx, json.RawMessage(raw), nil)
		data, _ := json.Marshal(out)
		if !out.IsError || !strings.Contains(string(data), "Turbo") {
			t.Fatalf("expected revocation error for %s, got %s", raw, data)
		}
	}
}

func TestFailedTradeResultPreservesTxHashAndRedactsSecrets(t *testing.T) {
	dataDir := t.TempDir()
	txHash := "0x" + strings.Repeat("e", 64)
	secretPK := "0x" + strings.Repeat("f", 64)

	tool := NewTradeTool(ToolConfig{
		ProjectID: 11,
		DataDir:   dataDir,
		Runner: func(_ context.Context, req RunnerRequest) (RunnerResponse, error) {
			return RunnerResponse{
				OK:            false,
				Action:        req.Action,
				WalletAlias:   "pm-main",
				WalletAddress: "0x" + strings.Repeat("1", 40),
				TxHash:        txHash,
				Error:         "reverted private_key=" + secretPK,
			}, nil
		},
	})

	out, err := tool.Call(context.Background(), json.RawMessage(`{"action":"fund_deposit_wallet","wallet_alias":"pm-main","params":{"amount":"1"}}`), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !out.IsError {
		t.Fatalf("expected IsError=true, got %+v", out)
	}
	rawOut, _ := json.Marshal(out)
	if !strings.Contains(string(rawOut), txHash) {
		t.Fatalf("failed tool output should preserve tx_hash %s, got %s", txHash, rawOut)
	}
	if strings.Contains(string(rawOut), secretPK) {
		t.Fatalf("failed tool output leaked secret: %s", rawOut)
	}

	store := wallet.NewAuditStore(dataDir, 0)
	page, err := store.Query(11, wallet.AuditFilter{Page: 1, PageSize: 10})
	if err != nil || page.Total != 1 {
		t.Fatalf("audit query failed: total=%d err=%v", page.Total, err)
	}
	item := page.Items[0]
	if item.Status != "error" || item.TxHash != txHash {
		t.Fatalf("unexpected audit item: %+v", item)
	}
	if strings.Contains(item.Error, secretPK) {
		t.Fatalf("audit error leaked secret: %s", item.Error)
	}
}
