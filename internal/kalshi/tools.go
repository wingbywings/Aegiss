package kalshi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/google/uuid"
	"github.com/wingbywings/Aegiss/internal/wallet"
)

// ToolConfig configures one or more layered Kalshi native tools for a session.
type ToolConfig struct {
	ProjectID  int64
	DataDir    string
	Client     *Client
	Resolver   CredentialResolver
	TurboCheck func() bool
	TurboMode  bool
	Allowed    func(ctx context.Context) bool
	OnUse      func()
}

type toolInput struct {
	Action  string         `json:"action"`
	Env     string         `json:"env,omitempty"`
	Account string         `json:"account,omitempty"`
	Params  map[string]any `json:"params,omitempty"`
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

func (c ToolConfig) client() *Client {
	if c.Client != nil {
		return c.Client
	}
	return NewClient()
}

type accountMetadata struct {
	Name        string `json:"name"`
	Env         string `json:"env"`
	KeyType     string `json:"key_type"`
	MaskedKeyID string `json:"masked_api_key_id"`
	Version     int64  `json:"version"`
}

func (c ToolConfig) listAccounts(ctx context.Context) ([]accountMetadata, error) {
	if c.Resolver == nil {
		return nil, errors.New("kalshi credential vault is not configured")
	}
	summaries, err := c.Resolver.ListKalshiAccounts(ctx, c.ProjectID)
	if err != nil {
		return nil, err
	}
	out := make([]accountMetadata, 0, len(summaries))
	for _, s := range summaries {
		meta := accountMetadata{
			Name:    s.Name,
			Version: s.Version,
			Env:     "unknown",
		}
		sec, err := c.Resolver.ResolveKalshiCredential(ctx, c.ProjectID, s.ID, s.Version)
		if err == nil && sec != nil {
			parsed, perr := ParseCredentialPayload(sec.Bytes())
			sec.Clear()
			if perr == nil {
				meta.Env = parsed.Env
				meta.KeyType = parsed.KeyType
				meta.MaskedKeyID = MaskAPIKeyID(parsed.APIKeyID)
				parsed.Clear()
			} else {
				meta.Env = "invalid"
			}
		}
		out = append(out, meta)
	}
	return out, nil
}

func (c ToolConfig) resolveAccount(ctx context.Context, requested string) (AccountSummary, *ParsedCredential, error) {
	if c.Resolver == nil {
		return AccountSummary{}, nil, errors.New("kalshi credential vault is not configured (configure a kalshi.api_key credential in Domain settings)")
	}
	summaries, err := c.Resolver.ListKalshiAccounts(ctx, c.ProjectID)
	if err != nil {
		return AccountSummary{}, nil, err
	}
	if len(summaries) == 0 {
		return AccountSummary{}, nil, errors.New("no active kalshi.api_key credential found in this project; add one under Settings -> Domain credentials")
	}

	reqName := strings.TrimSpace(requested)
	var chosen *AccountSummary
	if reqName != "" {
		// Exact match first, then unique case-insensitive match.
		for i := range summaries {
			if summaries[i].Name == reqName {
				chosen = &summaries[i]
				break
			}
		}
		if chosen == nil {
			var matches []AccountSummary
			for _, s := range summaries {
				if strings.EqualFold(s.Name, reqName) {
					matches = append(matches, s)
				}
			}
			if len(matches) == 1 {
				chosen = &matches[0]
			}
		}
		if chosen == nil {
			names := make([]string, 0, len(summaries))
			for _, s := range summaries {
				names = append(names, s.Name)
			}
			return AccountSummary{}, nil, fmt.Errorf("kalshi account %q not found; available accounts: %s", reqName, strings.Join(names, ", "))
		}
	} else {
		if len(summaries) > 1 {
			labels := make([]string, 0, len(summaries))
			for _, s := range summaries {
				envLabel := "?"
				if sec, err := c.Resolver.ResolveKalshiCredential(ctx, c.ProjectID, s.ID, s.Version); err == nil && sec != nil {
					if parsed, perr := ParseCredentialPayload(sec.Bytes()); perr == nil {
						envLabel = parsed.Env
						parsed.Clear()
					}
					sec.Clear()
				}
				labels = append(labels, fmt.Sprintf("%s (%s)", s.Name, envLabel))
			}
			return AccountSummary{}, nil, fmt.Errorf("multiple kalshi accounts configured (%s); specify 'account' explicitly to avoid mixing demo and prod", strings.Join(labels, ", "))
		}
		chosen = &summaries[0]
	}

	sec, err := c.Resolver.ResolveKalshiCredential(ctx, c.ProjectID, chosen.ID, chosen.Version)
	if err != nil {
		return AccountSummary{}, nil, err
	}
	defer sec.Clear()

	parsed, err := ParseCredentialPayload(sec.Bytes())
	if err != nil {
		return AccountSummary{}, nil, err
	}
	return *chosen, parsed, nil
}

func (c ToolConfig) appendAudit(action, accountName, maskedKeyID, env string, params map[string]any, status, orderID, errMsg string, durationMS int64, extras ...string) {
	if c.DataDir == "" || c.ProjectID <= 0 {
		return
	}
	chain := "kalshi"
	if env != "" {
		chain = "kalshi-" + env
	}
	store := wallet.NewAuditStore(c.DataDir, 0)
	_ = store.Append(c.ProjectID, wallet.AuditEvent{
		EventID:       uuid.NewString(),
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
		Action:        "kalshi_" + action,
		WalletAlias:   accountName,
		WalletAddress: maskedKeyID,
		Chain:         chain,
		Params:        params,
		Status:        status,
		OrderID:       orderID,
		DurationMS:    durationMS,
		Error:         RedactSecrets(errMsg, extras...),
		Source:        "kalshi",
	})
}

// NewMarketTool builds the public read-only market research tool (zero credential access).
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
			"env": map[string]any{
				"type":        "string",
				"enum":        []string{EnvProd, EnvDemo},
				"description": "可选：prod（默认）或 demo（沙箱行情）",
			},
			"params": map[string]any{
				"type":        "object",
				"description": "动作参数，例如 query/status/series_ticker/event_ticker/ticker/depth/limit/cursor/period_interval/start_ts/end_ts/with_nested_markets",
			},
		},
	}
	return actool.Build(actool.Spec{
		Name:        MarketToolName,
		Schema:      schema,
		Description: "Kalshi 公开预测市场行情与研究工具（只读，零凭据接触，支持 prod/demo）。支持 get_exchange_status、list_series、get_series、list_events、get_event、search_markets、get_market、get_orderbook（附隐含买/卖一与点差推导）、get_trades、get_candlesticks。",
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, raw json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if !cfg.checkAllowed(ctx) {
				return actool.Errorf("Kalshi market tool permission revoked or skill disabled."), nil
			}
			var in toolInput
			if err := json.Unmarshal(raw, &in); err != nil {
				return actool.Errorf("Invalid kalshi_market input JSON."), nil
			}
			if !containsAction(MarketActions, in.Action) {
				return actool.Errorf(fmt.Sprintf("Unsupported kalshi_market action %q.", in.Action)), nil
			}
			env, ok := NormalizeEnv(strings.ToLower(strings.TrimSpace(in.Env)))
			if !ok {
				return actool.Errorf(fmt.Sprintf("Invalid env %q (expected prod or demo).", in.Env)), nil
			}
			if cfg.OnUse != nil {
				cfg.OnUse()
			}
			data, err := cfg.client().CallMarket(ctx, env, in.Action, in.Params)
			if err != nil {
				return actool.Errorf(RedactSecrets(err.Error())), nil
			}
			return actool.Text(RedactSecrets(string(data))), nil
		},
	})
}

// NewPortfolioTool builds the read-only authenticated portfolio & order preview tool.
func NewPortfolioTool(cfg ToolConfig) actool.CoreTool {
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"action"},
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        PortfolioActions,
				"description": "只读账户与下单预览动作",
			},
			"account": map[string]any{
				"type":        "string",
				"description": "领域凭据名称（目的 kalshi.api_key）；项目仅配置 1 个有效凭据时可省略",
			},
			"params": map[string]any{
				"type":        "object",
				"description": "动作参数（如 ticker/event_ticker/order_id/status/settlement_status/limit/cursor/side/outcome/action/price/count）",
			},
		},
	}
	return actool.Build(actool.Spec{
		Name:        PortfolioToolName,
		Schema:      schema,
		Description: "Kalshi 账户持仓与订单预览工具（只读，使用项目凭据库 kalshi.api_key）。支持 list_accounts、get_balance、get_positions、list_orders、get_order、list_fills、list_settlements、preview_order。",
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, raw json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if !cfg.checkAllowed(ctx) {
				return actool.Errorf("Kalshi portfolio tool permission revoked or skill disabled."), nil
			}
			var in toolInput
			if err := json.Unmarshal(raw, &in); err != nil {
				return actool.Errorf("Invalid kalshi_portfolio input JSON."), nil
			}
			if !containsAction(PortfolioActions, in.Action) {
				return actool.Errorf(fmt.Sprintf("Unsupported kalshi_portfolio action %q (read-only tool).", in.Action)), nil
			}
			if cfg.OnUse != nil {
				cfg.OnUse()
			}
			started := time.Now()
			if in.Action == "list_accounts" {
				accounts, err := cfg.listAccounts(ctx)
				dur := time.Since(started).Milliseconds()
				if err != nil {
					cfg.appendAudit(in.Action, in.Account, "", "", in.Params, "error", "", err.Error(), dur)
					return actool.Errorf(RedactSecrets(err.Error())), nil
				}
				out, _ := json.Marshal(map[string]any{"accounts": accounts})
				cfg.appendAudit(in.Action, "", "", "", in.Params, "ok", "", "", dur)
				return actool.Text(RedactSecrets(string(out))), nil
			}

			acc, cred, err := cfg.resolveAccount(ctx, in.Account)
			if err != nil {
				cfg.appendAudit(in.Action, in.Account, "", "", in.Params, "error", "", err.Error(), time.Since(started).Milliseconds())
				return actool.Errorf(RedactSecrets(err.Error())), nil
			}
			defer cred.Clear()
			masked := MaskAPIKeyID(cred.APIKeyID)
			rawKey := cred.APIKeyID

			data, err := cfg.client().CallPortfolio(ctx, cred, in.Action, in.Params)
			dur := time.Since(started).Milliseconds()
			if err != nil {
				cfg.appendAudit(in.Action, acc.Name, masked, cred.Env, in.Params, "error", "", err.Error(), dur, rawKey)
				return actool.Errorf(RedactSecrets(err.Error(), rawKey)), nil
			}
			cfg.appendAudit(in.Action, acc.Name, masked, cred.Env, in.Params, "ok", "", "", dur, rawKey)
			return actool.Text(RedactSecrets(string(data), rawKey)), nil
		},
	})
}

func summarizeTradeApproval(ctx context.Context, cfg ToolConfig, raw json.RawMessage) string {
	var in toolInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return "Approve Kalshi trade operation?"
	}
	envTag := "UNKNOWN"
	accLabel := strings.TrimSpace(in.Account)
	if cfg.Resolver != nil {
		if acc, cred, err := cfg.resolveAccount(ctx, in.Account); err == nil {
			envTag = strings.ToUpper(cred.Env)
			accLabel = acc.Name
			cred.Clear()
		}
	}
	parts := []string{fmt.Sprintf("[KALSHI %s] %s", envTag, in.Action)}
	if accLabel != "" {
		parts = append(parts, "account="+accLabel)
	}
	if in.Action == "place_order" {
		if norm, err := normalizeOrderParams(in.Params, false); err == nil {
			parts = append(parts,
				"ticker="+norm.Ticker,
				"side="+norm.Side,
				"price="+norm.PriceDollars,
				"count="+norm.CountFP,
				fmt.Sprintf("max_cost=$%.2f", norm.MaxCostDollars),
			)
			if norm.DerivedFrom != "" && norm.DerivedFrom != "v2_single_book" {
				parts = append(parts, "("+norm.DerivedFrom+")")
			}
			return "Approve " + strings.Join(parts, " ") + "?"
		}
	}
	if in.Action == "batch_place_orders" {
		if rawOrders, ok := in.Params["orders"].([]any); ok {
			var totalCost float64
			tickers := make([]string, 0, len(rawOrders))
			seen := map[string]bool{}
			for _, item := range rawOrders {
				if m, ok := item.(map[string]any); ok {
					if norm, err := normalizeOrderParams(m, false); err == nil {
						totalCost += norm.MaxCostDollars
						if !seen[norm.Ticker] && len(tickers) < 5 {
							seen[norm.Ticker] = true
							tickers = append(tickers, norm.Ticker)
						}
					}
				}
			}
			parts = append(parts, fmt.Sprintf("orders=%d", len(rawOrders)), fmt.Sprintf("total_max_cost=$%.2f", totalCost))
			if len(tickers) > 0 {
				parts = append(parts, "tickers="+strings.Join(tickers, ","))
			}
			return "Approve " + strings.Join(parts, " ") + "?"
		}
	}
	if in.Action == "transfer_shard" {
		if norm, err := normalizeTransferShardParams(in.Params, false); err == nil {
			parts = append(parts,
				fmt.Sprintf("shard=%d->%d", norm.SourceExchangeShard, norm.DestinationExchangeShard),
				fmt.Sprintf("sub=%d->%d", norm.SourceSubaccount, norm.DestinationSubaccount),
				fmt.Sprintf("amount=$%.2f (%d centicents)", norm.AmountUSD, norm.AmountCenticents),
			)
			return "Approve " + strings.Join(parts, " ") + "?"
		}
	}
	if in.Action == "batch_cancel_orders" {
		if rawIDs, ok := in.Params["ids"].([]any); ok {
			parts = append(parts, fmt.Sprintf("ids=%d", len(rawIDs)))
			return "Approve " + strings.Join(parts, " ") + "?"
		}
	}
	for _, key := range []string{"ticker", "order_id", "side", "outcome", "action", "price", "count", "reduce_by", "reduce_to"} {
		if v := stringParam(in.Params, key); v != "" {
			if len(v) > 28 {
				v = v[:14] + "…" + v[len(v)-6:]
			}
			parts = append(parts, key+"="+v)
		}
	}
	return "Approve " + strings.Join(parts, " ") + "?"
}

// NewTradeTool builds the approval-gated V2 event-market trading tool.
func NewTradeTool(cfg ToolConfig) actool.CoreTool {
	actionDesc := "预测市场 V2 写操作（均强制人工审批）"
	toolDesc := "Kalshi 预测市场 V2 下单交易、订单管理与跨分片资金划转工具（写操作，需项目凭据库 kalshi.api_key，默认强制人工审批）。支持 place_order、batch_place_orders、amend_order、decrease_order、cancel_order、batch_cancel_orders、cancel_all_orders、transfer_shard。"
	var usedTurbo atomic.Bool
	usedTurbo.Store(cfg.TurboMode)
	checkWrite := func(ctx context.Context) error {
		if usedTurbo.Load() && !cfg.turboEnabled() {
			return errors.New("Turbo permission revoked. Start a new session for manual approval.")
		}
		if !cfg.checkAllowed(ctx) {
			return errors.New("Kalshi trade tool permission revoked or skill disabled.")
		}
		return ctx.Err()
	}
	if cfg.turboEnabled() {
		actionDesc = "预测市场 V2 写操作（Turbo 模式已开启，在已授权权限内可直接执行并全量审计）"
		toolDesc = "Kalshi 预测市场 V2 下单交易、订单管理与跨分片资金划转工具（写操作，需项目凭据库 kalshi.api_key；Turbo 模式已开启：在当前任务要求与已授权权限范围内可直接执行，无需等待人工逐笔确认，全量审计）。支持 place_order、batch_place_orders、amend_order、decrease_order、cancel_order、batch_cancel_orders、cancel_all_orders、transfer_shard。"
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
			"account": map[string]any{
				"type":        "string",
				"description": "领域凭据名称（目的 kalshi.api_key）；项目仅配置 1 个有效凭据时可省略",
			},
			"params": map[string]any{
				"type":        "object",
				"description": "动作参数（订单：ticker/side/outcome/action/price/count/client_order_id/time_in_force/self_trade_prevention_type/expiration_time/post_only/reduce_only/order_id/reduce_by/reduce_to/orders/ids/exchange_index/market_ticker；划转 transfer_shard：source_exchange_shard/destination_exchange_shard/source_subaccount/destination_subaccount/amount_usd/amount_centicents/client_transfer_id）",
			},
		},
	}
	return actool.Build(actool.Spec{
		Name:        TradeToolName,
		Schema:      schema,
		Description: toolDesc,
		Permissions: func(ctx context.Context, raw json.RawMessage, _ permission.Context) permission.Decision {
			if cfg.turboEnabled() {
				usedTurbo.Store(true)
				return permission.Allowed()
			}
			return permission.AskUser(summarizeTradeApproval(ctx, cfg, raw))
		},
		Run: func(ctx context.Context, raw json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if err := checkWrite(ctx); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			var in toolInput
			if err := json.Unmarshal(raw, &in); err != nil {
				return actool.Errorf("Invalid kalshi_trade input JSON."), nil
			}
			if !containsAction(TradeActions, in.Action) {
				return actool.Errorf(fmt.Sprintf("Unsupported kalshi_trade action %q.", in.Action)), nil
			}
			if cfg.OnUse != nil {
				cfg.OnUse()
			}
			started := time.Now()
			acc, cred, err := cfg.resolveAccount(ctx, in.Account)
			if err != nil {
				cfg.appendAudit(in.Action, in.Account, "", "", in.Params, "error", "", err.Error(), time.Since(started).Milliseconds())
				return actool.Errorf(RedactSecrets(err.Error())), nil
			}
			defer cred.Clear()
			masked := MaskAPIKeyID(cred.APIKeyID)
			rawKey := cred.APIKeyID

			if err := checkWrite(ctx); err != nil {
				cfg.appendAudit(in.Action, acc.Name, masked, cred.Env, in.Params, "error", "", err.Error(), time.Since(started).Milliseconds(), rawKey)
				return actool.Errorf(err.Error()), nil
			}
			data, orderID, err := cfg.client().CallTrade(ctx, cred, in.Action, in.Params)
			dur := time.Since(started).Milliseconds()
			if err != nil {
				cfg.appendAudit(in.Action, acc.Name, masked, cred.Env, in.Params, "error", orderID, err.Error(), dur, rawKey)
				return actool.Errorf(RedactSecrets(err.Error(), rawKey)), nil
			}
			cfg.appendAudit(in.Action, acc.Name, masked, cred.Env, in.Params, "ok", orderID, "", dur, rawKey)
			return actool.Text(RedactSecrets(string(data), rawKey)), nil
		},
	})
}
