package intercept

import (
	"context"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestIsTurboTradingCall(t *testing.T) {
	cases := []struct {
		tool  string
		input string
		want  bool
	}{
		{"polymarket_market", `{"action":"search_markets"}`, true},
		{"polymarket_portfolio", `{"action":"wallet_status"}`, true},
		{"polymarket_trade", `{"action":"place_limit_order"}`, true},
		{"polymarket_trade", `{"action":"setup_approvals"}`, true},
		{"polymarket_trade", `{"action":"wrap_pusd"}`, true},
		{"polymarket_trade", `{"action":"unwrap_pusd"}`, true},
		{"kalshi_market", `{"action":"get_market"}`, true},
		{"kalshi_portfolio", `{"action":"get_balance"}`, true},
		{"kalshi_trade", `{"action":"place_order"}`, true},
		{"Bash", `{"command":"wdk-wallet transfer --chain base --alias a --to 0x1 --amount 0.01"}`, false},
		{"Bash", `{"command":"wdk-wallet export-backup --alias a"}`, false},
		{"wdk_trade", `{"action":"swap"}`, true},
		{"wdk_wallet", `{"action":"sign-message"}`, true},
		{"wdk_wallet", `{"action":"send-tx"}`, true},
		{"Bash", `{"command":"wdk-wallet list"}`, false},
		{"Bash", `{"command":"curl https://example.com"}`, false},
		{"Write", `{"file_path":"a.txt","content":"hi"}`, false},
	}
	for _, tc := range cases {
		if got := IsTurboTradingCall(tc.tool, []byte(tc.input)); got != tc.want {
			t.Errorf("IsTurboTradingCall(%q, %q) = %v, want %v", tc.tool, tc.input, got, tc.want)
		}
	}
}

func TestCoordinatorAssessTurboMode(t *testing.T) {
	coord := NewCoordinator(&db.AegissStore{}, 0, nil)
	coord.config = &Config{Tools: "*"}
	coord.ruleCache = compileRules([]*db.ApprovalRule{
		{
			ID:          1,
			Name:        "ask trades",
			ToolPattern: "polymarket_trade,kalshi_trade,wdk_trade,wdk_wallet,Bash",
			Action:      "ask",
			Enabled:     true,
			Priority:    50,
		},
		{
			ID:          2,
			Name:        "deny export-backup",
			ToolPattern: "Bash",
			ArgPattern:  `export-backup`,
			MatchType:   "regex",
			Action:      "deny",
			Enabled:     true,
			Priority:    100,
		},
		{
			ID:          3,
			Name:        "deny specific ticker",
			ToolPattern: "kalshi_trade",
			ArgPattern:  `FORBIDDEN`,
			MatchType:   "string",
			Action:      "deny",
			Enabled:     true,
			Priority:    100,
		},
	})

	// When Turbo is off, existing ask rule still applies unchanged.
	offCtx := WithContextInfo(context.Background(), ContextInfo{TurboMode: false})
	for _, tc := range []struct {
		tool  string
		input string
	}{
		{"polymarket_trade", `{"action":"place_limit_order"}`},
		{"polymarket_trade", `{"action":"setup_approvals"}`},
		{"wdk_wallet", `{"action":"send-tx"}`},
		{"wdk_wallet", `{"action":"sign-message"}`},
	} {
		_, _, _, d, err := coord.Assess(offCtx, tc.tool, []byte(tc.input))
		if err != nil || !d.Matched || d.Action != "ask" || d.DecisionSource != "" {
			t.Fatalf("expected normal ask for %s when turbo off, got d=%+v err=%v", tc.tool, d, err)
		}
	}

	// When Turbo is on, authorized trading tools auto-allow with decision_source="turbo".
	onCtx := WithContextInfo(context.Background(), ContextInfo{TurboMode: true})
	for _, tc := range []struct {
		tool  string
		input string
	}{
		{"polymarket_trade", `{"action":"place_limit_order","params":{"token_id":"1"}}`},
		{"polymarket_trade", `{"action":"setup_approvals","wallet_alias":"main"}`},
		{"polymarket_trade", `{"action":"wrap_pusd","wallet_alias":"main"}`},
		{"polymarket_trade", `{"action":"unwrap_pusd","wallet_alias":"main"}`},
		{"kalshi_trade", `{"action":"place_order","params":{"ticker":"BTC-1"}}`},
		{"wdk_trade", `{"action":"swap"}`},
		{"wdk_wallet", `{"action":"send-tx"}`},
		{"wdk_wallet", `{"action":"sign-message"}`},
	} {
		_, _, _, d, err := coord.Assess(onCtx, tc.tool, []byte(tc.input))
		if err != nil || !d.Matched || d.Action != "allow" || d.DecisionSource != "turbo" {
			t.Fatalf("expected turbo allow for %s, got d=%+v err=%v", tc.tool, d, err)
		}
	}

	// Hard deny rules MUST still block even under Turbo mode.
	_, _, _, d, err := coord.Assess(onCtx, "kalshi_trade", []byte(`{"action":"place_order","params":{"ticker":"FORBIDDEN"}}`))
	if err != nil || !d.Matched || d.Action != "deny" {
		t.Fatalf("expected deny for FORBIDDEN ticker in turbo mode, got d=%+v err=%v", d, err)
	}
	_, _, _, d, err = coord.Assess(onCtx, "Bash", []byte(`{"command":"wdk-wallet export-backup --alias a"}`))
	if err != nil || !d.Matched || d.Action != "deny" {
		t.Fatalf("expected deny for export-backup in turbo mode, got d=%+v err=%v", d, err)
	}

	// Non-trading Bash command MUST still hit the ask rule under Turbo mode.
	_, _, _, d, err = coord.Assess(onCtx, "Bash", []byte(`{"command":"wdk-wallet swap --chain base"}`))
	if err != nil || !d.Matched || d.Action != "ask" {
		t.Fatalf("expected ask for non-trading Bash in turbo mode, got d=%+v err=%v", d, err)
	}

	// Dynamic TurboCheck reflects runtime toggle immediately.
	flag := false
	dynCtx := WithContextInfo(context.Background(), ContextInfo{TurboCheck: func() bool { return flag }})
	_, _, _, d, _ = coord.Assess(dynCtx, "kalshi_trade", []byte(`{"action":"place_order"}`))
	if d.Action != "ask" {
		t.Fatalf("expected ask when dynamic flag false, got %+v", d)
	}
	flag = true
	_, _, _, d, _ = coord.Assess(dynCtx, "kalshi_trade", []byte(`{"action":"place_order"}`))
	if d.Action != "allow" || d.DecisionSource != "turbo" {
		t.Fatalf("expected turbo allow when dynamic flag true, got %+v", d)
	}
}
