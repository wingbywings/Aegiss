package intercept

import (
	"context"
	"encoding/json"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestIsTurboWDKCommand(t *testing.T) {
	allowed := []string{
		`wdk-wallet list`,
		`wdk-wallet balance --chain base --alias wdk-evm-1`,
		`wdk-wallet quote-transfer --chain base --alias wdk-evm-1 --to 0x1234 --amount 0.01`,
		`wdk-wallet transfer --chain base --alias wdk-evm-1 --to 0x1234 --amount 0.01`,
		`WDK_RPC_BASE=https://base.rpc wdk-wallet swap --chain base --alias wdk-evm-1 --token-in 0x1 --token-out 0x2 --amount 100`,
		`wdk-wallet bridge --chain arbitrum --target-chain optimism --alias wdk-evm-1 --token 0x1 --amount 100 --recipient 0x2`,
		`wdk-wallet send-tx --chain base --alias wdk-evm-1 --to 0x1 --data 0x --value 0`,
		`wdk-wallet sign-message --alias wdk-evm-1 --message "hello aegiss"`,
		`wdk-wallet tx-status --chain base --hash 0xabc 2>&1`,
		`wdk-wallet quote-swap --chain base --alias a --token-in 0x1 --token-out 0x2 --amount 1 && wdk-wallet swap --chain base --alias a --token-in 0x1 --token-out 0x2 --amount 1`,
		`/usr/local/bin/wdk-wallet address --alias wdk-evm-1`,
	}
	for _, cmd := range allowed {
		if !IsTurboWDKCommand(cmd) {
			t.Errorf("expected allowed WDK command: %q", cmd)
		}
	}

	denied := []string{
		``,
		`ls -la`,
		`wdk-wallet`,
		`wdk-wallet export-backup --alias wdk-evm-1`,
		`wdk-wallet unknown-cmd --alias wdk-evm-1`,
		`wdk-wallet transfer --chain base --to 0x1 --amount 1 && echo done`,
		`wdk-wallet transfer --chain base --to 0x1 --amount 1; rm -rf /`,
		`wdk-wallet transfer --chain base --to $(cat secret) --amount 1`,
		"wdk-wallet sign-message --alias a --message `id`",
		`wdk-wallet list > /tmp/out.txt`,
		`wdk-wallet list < /etc/passwd`,
		`wdk-wallet list 2>/tmp/err.txt`,
		`wdk-wallet list foo2>&1`,
		`LD_PRELOAD=/tmp/evil.so wdk-wallet list`,
		`(wdk-wallet list)`,
		`{ wdk-wallet list; }`,
		`wdk-wallet list <<EOF
hello
EOF`,
		`cat /library/latest/wdk.bgwkey`,
	}
	for _, cmd := range denied {
		if IsTurboWDKCommand(cmd) {
			t.Errorf("expected denied command: %q", cmd)
		}
	}
}

func TestIsTurboTradingCall(t *testing.T) {
	cases := []struct {
		tool  string
		input string
		want  bool
	}{
		{"polymarket_market", `{"action":"search_markets"}`, true},
		{"polymarket_portfolio", `{"action":"wallet_status"}`, true},
		{"polymarket_trade", `{"action":"place_limit_order"}`, true},
		{"kalshi_market", `{"action":"get_market"}`, true},
		{"kalshi_portfolio", `{"action":"get_balance"}`, true},
		{"kalshi_trade", `{"action":"place_order"}`, true},
		{"Bash", `{"command":"wdk-wallet transfer --chain base --alias a --to 0x1 --amount 0.01"}`, true},
		{"Bash", `{"command":"wdk-wallet export-backup --alias a"}`, false},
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
			ToolPattern: "polymarket_trade,kalshi_trade,Bash",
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
	_, _, _, d, err := coord.Assess(offCtx, "polymarket_trade", json.RawMessage(`{"action":"place_limit_order"}`))
	if err != nil || !d.Matched || d.Action != "ask" || d.DecisionSource != "" {
		t.Fatalf("expected normal ask when turbo off, got d=%+v err=%v", d, err)
	}

	// When Turbo is on, authorized trading tools auto-allow with decision_source="turbo".
	onCtx := WithContextInfo(context.Background(), ContextInfo{TurboMode: true})
	for _, tc := range []struct {
		tool  string
		input string
	}{
		{"polymarket_trade", `{"action":"place_limit_order","params":{"token_id":"1"}}`},
		{"kalshi_trade", `{"action":"place_order","params":{"ticker":"BTC-1"}}`},
		{"Bash", `{"command":"wdk-wallet swap --chain base --alias a --token-in 0x1 --token-out 0x2 --amount 100"}`},
	} {
		_, _, _, d, err = coord.Assess(onCtx, tc.tool, []byte(tc.input))
		if err != nil || !d.Matched || d.Action != "allow" || d.DecisionSource != "turbo" {
			t.Fatalf("expected turbo allow for %s, got d=%+v err=%v", tc.tool, d, err)
		}
	}

	// Hard deny rules MUST still block even under Turbo mode.
	_, _, _, d, err = coord.Assess(onCtx, "kalshi_trade", []byte(`{"action":"place_order","params":{"ticker":"FORBIDDEN"}}`))
	if err != nil || !d.Matched || d.Action != "deny" {
		t.Fatalf("expected deny for FORBIDDEN ticker in turbo mode, got d=%+v err=%v", d, err)
	}
	_, _, _, d, err = coord.Assess(onCtx, "Bash", []byte(`{"command":"wdk-wallet export-backup --alias a"}`))
	if err != nil || !d.Matched || d.Action != "deny" {
		t.Fatalf("expected deny for export-backup in turbo mode, got d=%+v err=%v", d, err)
	}

	// Non-trading Bash command MUST still hit the ask rule under Turbo mode.
	_, _, _, d, err = coord.Assess(onCtx, "Bash", []byte(`{"command":"rm temp.txt"}`))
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
