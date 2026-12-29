// Package wdk exposes capability-scoped EVM operations through a dedicated sandbox.
package wdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/wallet"
)

const (
	MarketToolName    = "wdk_market"
	PortfolioToolName = "wdk_portfolio"
	TradeToolName     = "wdk_trade"
	WalletToolName    = "wdk_wallet"
)

type ToolMeta struct {
	Name        string
	Description string
	DefaultOff  bool
}

func CatalogMeta() []ToolMeta {
	return []ToolMeta{
		{MarketToolName, "WDK 公开链上查询，余额、交易状态、合约只读调用与支持链。", false},
		{PortfolioToolName, "WDK 钱包列表、地址、余额和转账、兑换、跨链预估（只读）。", true},
		{TradeToolName, "WDK 转账、Velora 兑换、USDT0 跨链，需明确钱包与费用上限。", true},
		{WalletToolName, "WDK 消息签名、合约交易，默认需人工审批。", true},
	}
}

func IsDefaultOff(name string) bool {
	return name == PortfolioToolName || name == TradeToolName || name == WalletToolName
}

var actions = map[string][]string{
	MarketToolName:    {"chains", "balance", "tx-status", "call"},
	PortfolioToolName: {"list", "address", "balance", "quote-transfer", "quote-swap", "quote-bridge"},
	TradeToolName:     {"transfer", "swap", "bridge"},
	WalletToolName:    {"sign-message", "send-tx"},
}

type RunnerRequest struct {
	Mode        string            `json:"mode"`
	Action      string            `json:"action"`
	WalletAlias string            `json:"wallet_alias,omitempty"`
	Params      map[string]string `json:"params,omitempty"`
}

type RunnerFunc func(context.Context, RunnerRequest) (json.RawMessage, error)

type ToolConfig struct {
	ProjectID                     int64
	DataDir, WorkDir, LibraryRoot string
	Sandbox                       *sandbox.Manager
	TurboMode                     bool
	TurboCheck                    func() bool
	OnUse                         func()
	Allowed                       func(context.Context) bool
	Runner                        RunnerFunc
}

func NewMarketTool(c ToolConfig) actool.CoreTool    { return build(c, MarketToolName) }
func NewPortfolioTool(c ToolConfig) actool.CoreTool { return build(c, PortfolioToolName) }
func NewTradeTool(c ToolConfig) actool.CoreTool     { return build(c, TradeToolName) }
func NewWalletTool(c ToolConfig) actool.CoreTool    { return build(c, WalletToolName) }

func build(c ToolConfig, name string) actool.CoreTool {
	// Concurrent calls can share a tool instance. Once any call has bypassed
	// approval, fail closed on revocation until a new session starts.
	isWrite := name == TradeToolName || name == WalletToolName
	var usedTurbo atomic.Bool
	usedTurbo.Store(isWrite && c.TurboMode)
	turboEnabled := func() bool {
		if c.TurboCheck != nil {
			return c.TurboCheck()
		}
		return c.TurboMode
	}
	permitted := func(ctx context.Context) bool {
		return c.Allowed != nil && c.Allowed(ctx) && (!usedTurbo.Load() || turboEnabled())
	}
	var description string
	for _, m := range CatalogMeta() {
		if m.Name == name {
			description = m.Description
		}
	}
	if isWrite && turboEnabled() {
		description += "（Turbo 模式已开启：在当前任务要求与已授权权限范围内可直接执行，无需等待人工逐笔确认，全量审计）"
	}
	props := map[string]any{
		"action": map[string]any{"type": "string", "enum": actions[name]},
		"params": map[string]any{"type": "object", "additionalProperties": map[string]string{"type": "string"}, "description": "String values. Use chain, address, token, to, amount, token_in, token_out, min_out, target_chain, recipient, max_fee_wei, max_token_fee, hash, data, value or message. Amounts are base units. See tether-wdk."},
	}
	required := []string{"action"}
	if name != MarketToolName {
		props["wallet_alias"] = map[string]string{"type": "string"}
		if name == TradeToolName || name == WalletToolName {
			required = append(required, "wallet_alias")
		}
	}
	return actool.Build(actool.Spec{
		Name: name, Description: description,
		Schema: map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false},
		Permissions: func(_ context.Context, raw json.RawMessage, _ permission.Context) permission.Decision {
			turbo := isWrite && turboEnabled()
			if turbo {
				usedTurbo.Store(true)
			}
			if isWrite && !turbo {
				return permission.AskUser(fmt.Sprintf("WDK %s · %s", name, raw))
			}
			return permission.Allowed()
		},
		Run: func(ctx context.Context, raw json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var in struct {
				Action      string            `json:"action"`
				WalletAlias string            `json:"wallet_alias"`
				Params      map[string]string `json:"params"`
			}
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if len(raw) > 32768 || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !slices.Contains(actions[name], in.Action) {
				return actool.Errorf("Invalid WDK action or parameters"), nil
			}
			if name == MarketToolName && (in.WalletAlias != "" || in.Action == "balance" && in.Params["address"] == "") ||
				(name == TradeToolName || name == WalletToolName) && in.WalletAlias == "" {
				return actool.Errorf("Invalid wallet selection"), nil
			}
			if !permitted(ctx) {
				return actool.Errorf("WDK permission revoked"), nil
			}
			if c.OnUse != nil {
				c.OnUse()
			}
			req := RunnerRequest{name, in.Action, in.WalletAlias, in.Params}
			data, err := c.execute(ctx, req, permitted)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(string(data)), nil
		},
	})
}

func wdkRPCEnv() []string {
	var env []string
	for _, key := range []string{"WDK_RPC_ETH", "WDK_RPC_BASE", "WDK_RPC_ARBITRUM", "WDK_RPC_OPTIMISM", "WDK_RPC_POLYGON", "WDK_RPC_BSC"} {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || u.Fragment != "" {
			continue
		}
		loopback := net.ParseIP(u.Hostname()).IsLoopback() || strings.EqualFold(u.Hostname(), "localhost")
		if u.Scheme == "https" || (u.Scheme == "http" && loopback) {
			env = append(env, key+"="+raw)
		}
	}
	return env
}

// extractJSONObject accepts clean JSON stdout or falls back to the last JSON
// object line when runtime warnings are interleaved with stderr/stdout.
func extractJSONObject(raw string) ([]byte, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	if json.Valid([]byte(trimmed)) && strings.HasPrefix(trimmed, "{") {
		return []byte(trimmed), true
	}
	if idx := strings.LastIndex(trimmed, "\n{"); idx >= 0 {
		candidate := strings.TrimSpace(trimmed[idx+1:])
		if json.Valid([]byte(candidate)) {
			return []byte(candidate), true
		}
	}
	return nil, false
}

func extractRunnerError(raw string, timedOut bool, fallbackErr error) string {
	if timedOut {
		return "WDK runner timed out. Verify transaction status before retrying."
	}
	if payload, ok := extractJSONObject(raw); ok {
		var errObj struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(payload, &errObj) == nil && strings.TrimSpace(errObj.Error) != "" {
			return wallet.RedactSecrets(strings.TrimSpace(errObj.Error))
		}
	}
	trimmed := wallet.RedactSecrets(strings.TrimSpace(raw))
	if trimmed != "" {
		if len(trimmed) > 300 {
			trimmed = trimmed[:300]
		}
		return trimmed
	}
	if fallbackErr != nil && strings.TrimSpace(fallbackErr.Error()) != "" {
		return wallet.RedactSecrets(strings.TrimSpace(fallbackErr.Error()))
	}
	return "Check wallet, route, amounts, fee limits and RPC availability."
}

func (c ToolConfig) execute(ctx context.Context, req RunnerRequest, permitted func(context.Context) bool) (json.RawMessage, error) {
	if c.Runner != nil {
		if !permitted(ctx) {
			return nil, errors.New("WDK permission revoked")
		}
		return c.Runner(ctx, req)
	}
	sb := c.Sandbox
	if c.ProjectID <= 0 || sb == nil || !sb.Enabled() || !sb.WDKImageReady(ctx) {
		return nil, errors.New("WDK requires the dedicated Dockerfile.sandbox.wdk image")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	signer := req.Mode != MarketToolName
	ownerID := fmt.Sprintf("wdk-p%d", c.ProjectID)
	projID := c.ProjectID
	if !signer {
		ownerID = fmt.Sprintf("wdk-market-p%d", c.ProjectID)
		projID = 0
	}
	target := sandbox.Target{Scope: sandbox.ScopeEphemeral, OwnerID: ownerID, ProjectID: projID, ImageOverride: sb.WDKImage(), Signer: signer}
	if !permitted(ctx) {
		return nil, errors.New("WDK permission revoked")
	}
	start := time.Now()
	res := sb.Exec(ctx, target, sandbox.ExecSpec{Cmd: []string{"node", "/opt/aegiss-wdk/runner.mjs"}, Stdin: raw, Env: wdkRPCEnv(), Timeout: 90 * time.Second, MaxOutput: 1 << 20, KillOnAbort: true})
	status := "ok"
	var out struct {
		Hash string `json:"tx_hash"`
	}
	payload, okJSON := extractJSONObject(res.Output)
	if res.Err != nil || res.ExitCode != 0 || res.OutputTruncated || res.TimedOut || !okJSON || json.Unmarshal(payload, &out) != nil {
		status = "error"
	}
	errMsg := ""
	if status != "ok" {
		errMsg = extractRunnerError(res.Output, res.TimedOut, res.Err)
	}
	if c.DataDir != "" {
		_ = wallet.NewAuditStore(c.DataDir, 0).Append(c.ProjectID, wallet.AuditEvent{Source: "wdk", Action: req.Action, WalletAlias: req.WalletAlias, Chain: req.Params["chain"], Status: status, DurationMS: time.Since(start).Milliseconds(), TxHash: out.Hash, Error: errMsg})
	}
	if status != "ok" {
		if signer && (req.Mode == TradeToolName || req.Mode == WalletToolName) && !res.TimedOut {
			return nil, fmt.Errorf("WDK runner failed: %s. Verify transaction status before retrying.", errMsg)
		}
		return nil, fmt.Errorf("WDK runner failed: %s", errMsg)
	}
	return json.RawMessage(payload), nil
}
