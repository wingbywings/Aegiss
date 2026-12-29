// Package polymarket provides Aegiss's layered Polymarket prediction market tools:
//   - polymarket_market: public read-only market research via Go HTTP client (zero key access)
//   - polymarket_portfolio: read-only Deposit Wallet (POLY_1271) / EOA portfolio/orders/trades & order preview via Node runner
//   - polymarket_trade: approval-gated Deposit Wallet (POLY_1271) / EOA trading & on-chain CTF operations via Node runner
package polymarket

// Native tool names registered into the Aegiss session catalog and runtime.
const (
	MarketToolName    = "polymarket_market"
	PortfolioToolName = "polymarket_portfolio"
	TradeToolName     = "polymarket_trade"
)

// Runner modes enforced by both Go and pm-runner.mjs.
const (
	ModePortfolio = "portfolio"
	ModeTrade     = "trade"
)

// Default public Polymarket endpoints.
const (
	DefaultGammaURL  = "https://gamma-api.polymarket.com"
	DefaultCLOBURL   = "https://clob.polymarket.com"
	DefaultDataURL   = "https://data-api.polymarket.com"
	DefaultPolygonRPC = "https://polygon-bor-rpc.publicnode.com"
)

// Action allowlists for each layer.
var MarketActions = []string{
	"search_markets",
	"get_event",
	"get_market",
	"get_orderbook",
	"get_midpoint_spread",
	"get_price_history",
	"get_public_positions",
}

var PortfolioActions = []string{
	"list_wallets",
	"wallet_status",
	"approvals_status",
	"get_my_positions",
	"list_open_orders",
	"list_trades",
	"preview_order",
}

var TradeActions = []string{
	"setup_approvals",
	"fund_deposit_wallet",
	"withdraw_deposit_wallet",
	"wrap_pusd",
	"unwrap_pusd",
	"place_limit_order",
	"place_market_order",
	"cancel_order",
	"cancel_all_orders",
	"split",
	"merge",
	"redeem",
}

// ToolMeta describes one Polymarket tool for session catalog registration.
type ToolMeta struct {
	Name        string
	Description string
	DefaultOff  bool
}

// CatalogMeta returns metadata for all three layered Polymarket tools in stable order.
func CatalogMeta() []ToolMeta {
	return []ToolMeta{
		{
			Name:        MarketToolName,
			Description: "Polymarket 公开行情与市场研究（只读，零私钥接触）：搜索市场、事件/市场详情、订单簿深度、中间价与点差、历史价格曲线、公开地址持仓。需先关联 polymarket 技能。",
			DefaultOff:  false,
		},
		{
			Name:        PortfolioToolName,
			Description: "Polymarket 账户持仓与订单预览（只读，默认 Deposit Wallet POLY_1271 signature_type=3，兼容 wallet_mode=eoa）：列出可用钱包、Polygon 余额（EOA POL 与 Deposit Wallet/EOA 的 USDC.e/pUSD）、授权状态检查（approvals_status）、我的持仓与 P&L、挂单、成交历史、下单预览。需先关联 polymarket 技能并显式勾选。",
			DefaultOff:  true,
		},
		{
			Name:        TradeToolName,
			Description: "Polymarket 下单交易与链上操作（写操作，默认 Deposit Wallet POLY_1271 signature_type=3，兼容 wallet_mode=eoa，默认人工审批）：授权、EOA↔Deposit Wallet 资金划转（fund_deposit_wallet/withdraw_deposit_wallet）、pUSD 封装/解封、限价/市价下单、撤单、split、merge、redeem。需先关联 polymarket 技能并显式勾选。",
			DefaultOff:  true,
		},
	}
}

// IsDefaultOff reports whether the given tool name stays disabled when following defaults.
func IsDefaultOff(name string) bool {
	return name == PortfolioToolName || name == TradeToolName
}

func containsAction(allowed []string, action string) bool {
	for _, a := range allowed {
		if a == action {
			return true
		}
	}
	return false
}
