package polymarket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"

	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/wallet"
)

// ToolConfig configures one or more layered Polymarket native tools for a session.
type ToolConfig struct {
	ProjectID    int64
	DataDir      string
	WorkDir      string
	LibraryRoot     string
	Sandbox         *sandbox.Manager
	MarketClient    *MarketClient
	RelayerResolver RelayerCredentialResolver
	Runner          RunnerFunc
	TurboCheck   func() bool
	TurboMode    bool
	Allowed      func(ctx context.Context) bool
	OnUse        func()
}

type toolInput struct {
	Action      string         `json:"action"`
	WalletAlias string         `json:"wallet_alias,omitempty"`
	Params      map[string]any `json:"params,omitempty"`
}

func (c ToolConfig) turboEnabled() bool {
	if c.TurboCheck != nil {
		return c.TurboCheck()
	}
	return c.TurboMode
}

func (c ToolConfig) checkAllowed(ctx context.Context) bool {
	if c.Allowed == nil {
		return true
	}
	return c.Allowed(ctx)
}

func (c ToolConfig) marketClient() *MarketClient {
	if c.MarketClient != nil {
		return c.MarketClient
	}
	return NewMarketClient()
}

// NewMarketTool builds the public read-only market research tool (zero key access).
func NewMarketTool(cfg ToolConfig) actool.CoreTool {
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"action"},
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        MarketActions,
				"description": "只读市场研究动作",
			},
			"params": map[string]any{
				"type":        "object",
				"description": "动作参数，例如 query/limit/active/closed/tag_id/event_id/market_id/slug/condition_id/token_id/interval/address",
			},
		},
	}
	return actool.Build(actool.Spec{
		Name:        MarketToolName,
		Schema:      schema,
		Description: "Polymarket 公开行情与市场研究工具（只读，零私钥接触）。支持 search_markets、get_event、get_market、get_orderbook、get_midpoint_spread、get_price_history、get_public_positions。",
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, raw json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if !cfg.checkAllowed(ctx) {
				return actool.Errorf("Polymarket market tool permission revoked or skill disabled."), nil
			}
			var in toolInput
			if err := json.Unmarshal(raw, &in); err != nil {
				return actool.Errorf("Invalid polymarket_market input JSON."), nil
			}
			if !containsAction(MarketActions, in.Action) {
				return actool.Errorf(fmt.Sprintf("Unsupported polymarket_market action %q.", in.Action)), nil
			}
			if cfg.OnUse != nil {
				cfg.OnUse()
			}
			data, err := cfg.marketClient().Call(ctx, in.Action, in.Params)
			if err != nil {
				return actool.Errorf(wallet.RedactSecrets(err.Error())), nil
			}
			return actool.Text(redactResult(data)), nil
		},
	})
}

// NewPortfolioTool builds the read-only EOA portfolio & order preview tool.
func NewPortfolioTool(cfg ToolConfig) actool.CoreTool {
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"action"},
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        PortfolioActions,
				"description": "只读账户与预览动作",
			},
			"wallet_alias": map[string]any{
				"type":        "string",
				"description": "可选：.bgwkey 钱包别名（多个钱包时必须指定）",
			},
			"params": map[string]any{
				"type":        "object",
				"description": "动作参数（如 wallet_mode=deposit_wallet|eoa/token_id/side/price/size/shares/amount/min_price/max_price/market 等）",
			},
		},
	}
	return actool.Build(actool.Spec{
		Name:        PortfolioToolName,
		Schema:      schema,
		Description: "Polymarket 账户持仓与订单预览工具（只读，默认 Deposit Wallet POLY_1271 signature_type=3，支持 wallet_mode=eoa）。支持 list_wallets、wallet_status、approvals_status、get_my_positions、list_open_orders、list_trades、preview_order。",
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, raw json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if !cfg.checkAllowed(ctx) {
				return actool.Errorf("Polymarket portfolio tool permission revoked or skill disabled."), nil
			}
			var in toolInput
			if err := json.Unmarshal(raw, &in); err != nil {
				return actool.Errorf("Invalid polymarket_portfolio input JSON."), nil
			}
			if !containsAction(PortfolioActions, in.Action) {
				return actool.Errorf(fmt.Sprintf("Unsupported polymarket_portfolio action %q (read-only tool).", in.Action)), nil
			}
			if cfg.OnUse != nil {
				cfg.OnUse()
			}
			resp, err := ExecuteRunner(ctx, cfg, RunnerRequest{
				Mode:        ModePortfolio,
				Action:      in.Action,
				WalletAlias: strings.TrimSpace(in.WalletAlias),
				Params:      in.Params,
			})
			if err != nil {
				return actool.Errorf(wallet.RedactSecrets(err.Error())), nil
			}
			out, _ := json.Marshal(resp)
			if !resp.OK {
				return actool.Errorf(wallet.RedactSecrets(string(out))), nil
			}
			return actool.Text(redactResult(out)), nil
		},
	})
}

func summarizeTradeApproval(raw json.RawMessage) string {
	var in toolInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return "Execute Polymarket trade operation?"
	}
	parts := []string{fmt.Sprintf("Polymarket %s", in.Action)}
	if alias := strings.TrimSpace(in.WalletAlias); alias != "" {
		parts = append(parts, "wallet="+alias)
	}
	for _, key := range []string{"wallet_mode", "token_id", "condition_id", "order_id", "side", "price", "size", "shares", "amount", "min_price", "max_price", "asset", "to", "raw_units", "onramp_address", "offramp_address"} {
		if v := stringParam(in.Params, key); v != "" {
			if len(v) > 24 && key != "to" && key != "asset" && key != "onramp_address" && key != "offramp_address" {
				v = v[:12] + "…" + v[len(v)-6:]
			}
			parts = append(parts, key+"="+v)
		}
	}
	return "Approve " + strings.Join(parts, " ") + "?"
}

// NewTradeTool builds the approval-gated EOA trading & CTF write tool.
func NewTradeTool(cfg ToolConfig) actool.CoreTool {
	actionDesc := "交易或链上写操作（均需人工审批确认）"
	toolDesc := "Polymarket 下单交易与链上操作工具（写操作，默认 Deposit Wallet POLY_1271 signature_type=3，支持 wallet_mode=eoa，默认触发人工审批）。支持 setup_approvals、fund_deposit_wallet、withdraw_deposit_wallet、wrap_pusd、unwrap_pusd、place_limit_order、place_market_order、cancel_order、cancel_all_orders、split、merge、redeem。"
	var usedTurbo atomic.Bool
	usedTurbo.Store(cfg.TurboMode)
	checkWrite := func(ctx context.Context) error {
		if usedTurbo.Load() && !cfg.turboEnabled() {
			return errors.New("Turbo permission revoked. Start a new session for manual approval.")
		}
		if !cfg.checkAllowed(ctx) {
			return errors.New("Polymarket trade tool permission revoked or skill disabled.")
		}
		return ctx.Err()
	}
	if cfg.turboEnabled() {
		actionDesc = "交易或链上写操作（Turbo 模式已开启，在已授权权限内可直接执行并全量审计）"
		toolDesc = "Polymarket 下单交易与链上操作工具（写操作，默认 Deposit Wallet POLY_1271 signature_type=3，支持 wallet_mode=eoa；Turbo 模式已开启：在当前任务要求与已授权权限范围内可直接执行，无需等待人工逐笔确认，全量审计）。支持 setup_approvals、fund_deposit_wallet、withdraw_deposit_wallet、wrap_pusd、unwrap_pusd、place_limit_order、place_market_order、cancel_order、cancel_all_orders、split、merge、redeem。"
	}
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"action"},
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        TradeActions,
				"description": actionDesc,
			},
			"wallet_alias": map[string]any{
				"type":        "string",
				"description": "可选：.bgwkey 钱包别名（多个钱包时必须指定）",
			},
			"params": map[string]any{
				"type":        "object",
				"description": "动作参数（如 wallet_mode=deposit_wallet|eoa/token_id/condition_id/side/price/size/shares/amount/min_price/max_price/order_id/tick_size/neg_risk；fund_deposit_wallet/withdraw_deposit_wallet 支持 asset/amount(含max)/raw_units；setup_approvals 在 eoa 模式支持 scope=all|v2_minimal|neg_risk、include_neg_risk_adapter）",
			},
		},
	}
	return actool.Build(actool.Spec{
		Name:        TradeToolName,
		Schema:      schema,
		Description: toolDesc,
		Permissions: func(_ context.Context, raw json.RawMessage, _ permission.Context) permission.Decision {
			if cfg.turboEnabled() {
				usedTurbo.Store(true)
				return permission.Allowed()
			}
			return permission.AskUser(summarizeTradeApproval(raw))
		},
		Run: func(ctx context.Context, raw json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if err := checkWrite(ctx); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			var in toolInput
			if err := json.Unmarshal(raw, &in); err != nil {
				return actool.Errorf("Invalid polymarket_trade input JSON."), nil
			}
			if !containsAction(TradeActions, in.Action) {
				return actool.Errorf(fmt.Sprintf("Unsupported polymarket_trade action %q.", in.Action)), nil
			}
			if cfg.OnUse != nil {
				cfg.OnUse()
			}
			resp, err := ExecuteRunner(ctx, cfg, RunnerRequest{
				Mode:        ModeTrade,
				beforeWrite: checkWrite,
				Action:      in.Action,
				WalletAlias: strings.TrimSpace(in.WalletAlias),
				Params:      in.Params,
			})
			if err != nil {
				return actool.Errorf(wallet.RedactSecrets(err.Error())), nil
			}
			out, _ := json.Marshal(resp)
			if !resp.OK {
				return actool.Errorf(wallet.RedactSecrets(string(out))), nil
			}
			return actool.Text(redactResult(out)), nil
		},
	})
}

// Preserve only schema-known public identifiers. Free-form strings and errors
// still use the wallet redactor, including unknown 32-byte values.
var publicHash = regexp.MustCompile(`(?i)^0x[a-f0-9]{64}$`)

func redactResult(raw []byte) string {
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return wallet.RedactSecrets(string(raw))
	}
	var clean func(string, any) any
	clean = func(key string, v any) any {
		switch x := v.(type) {
		case map[string]any:
			for k, item := range x {
				switch strings.ToLower(strings.ReplaceAll(k, "_", "")) {
				case "privatekey", "mnemonic", "seedphrase", "secretkey", "passphrase", "apisecret":
					x[k] = "[REDACTED]"
				default:
					x[k] = clean(k, item)
				}
			}
		case []any:
			for i, item := range x {
				x[i] = clean(key, item)
			}
		case string:
			switch strings.ToLower(strings.ReplaceAll(key, "_", "")) {
			case "conditionid", "market", "orderid", "transactionhash", "transactionshashes", "txhash", "txhashes", "hash", "id":
				if publicHash.MatchString(x) {
					return x
				}
			}
			return wallet.RedactSecrets(x)
		}
		return v
	}
	data, err := json.Marshal(clean("", value))
	if err != nil {
		return wallet.RedactSecrets(string(raw))
	}
	return string(data)
}
