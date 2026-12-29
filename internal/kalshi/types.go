// Package kalshi provides Aegiss's layered Kalshi prediction market tools:
//   - kalshi_market: public read-only market research via Go HTTP client (zero credential access)
//   - kalshi_portfolio: read-only account balance/positions/orders/fills/settlements & order preview
//   - kalshi_trade: approval-gated V2 event-market order management & shard transfers (place/batch/amend/decrease/cancel/transfer_shard)
package kalshi

// Native tool names registered into the Aegiss session catalog and runtime.
const (
	MarketToolName    = "kalshi_market"
	PortfolioToolName = "kalshi_portfolio"
	TradeToolName     = "kalshi_trade"
)

// CredentialPurpose is the project credential vault purpose for Kalshi API keys.
const CredentialPurpose = "kalshi.api_key"

// Supported Kalshi environments.
const (
	EnvProd = "prod"
	EnvDemo = "demo"
)

// Default read and trading hosts (Kalshi enforces read/write host separation).
const (
	DefaultProdReadURL  = "https://external-api-read.kalshi.com/trade-api/v2"
	DefaultProdTradeURL = "https://external-api.kalshi.com/trade-api/v2"
	DefaultDemoReadURL  = "https://external-api-read.demo.kalshi.co/trade-api/v2"
	DefaultDemoTradeURL = "https://external-api.demo.kalshi.co/trade-api/v2"
)

// Action allowlists for each layer.
var MarketActions = []string{
	"get_exchange_status",
	"list_series",
	"get_series",
	"list_events",
	"get_event",
	"search_markets",
	"get_market",
	"get_orderbook",
	"get_trades",
	"get_candlesticks",
}

var PortfolioActions = []string{
	"list_accounts",
	"get_balance",
	"get_positions",
	"list_orders",
	"get_order",
	"list_fills",
	"list_settlements",
	"preview_order",
}

var TradeActions = []string{
	"place_order",
	"batch_place_orders",
	"amend_order",
	"decrease_order",
	"cancel_order",
	"batch_cancel_orders",
	"cancel_all_orders",
	"transfer_shard",
}

// ToolMeta describes one Kalshi tool for session catalog registration.
type ToolMeta struct {
	Name        string
	Description string
	DefaultOff  bool
}

// CatalogMeta returns metadata for all three layered Kalshi tools in stable order.
func CatalogMeta() []ToolMeta {
	return []ToolMeta{
		{
			Name:        MarketToolName,
			Description: "Kalshi 公开行情与市场研究（只读，零凭据接触，支持 prod/demo）：交易所状态、Series/Event/Market 查询、市场搜索、订单簿与隐含点差推导、成交记录、K 线。需先关联 kalshi 技能。",
			DefaultOff:  false,
		},
		{
			Name:        PortfolioToolName,
			Description: "Kalshi 账户持仓与订单预览（只读，需领域凭据 kalshi.api_key）：列出已配置账户、余额、持仓、挂单、成交、结算记录、下单预演与费用估算。需先关联 kalshi 技能并显式勾选。",
			DefaultOff:  true,
		},
		{
			Name:        TradeToolName,
			Description: "Kalshi 预测市场 V2 下单交易、订单管理与跨分片资金划转（写操作，需领域凭据 kalshi.api_key，默认人工审批）：下单、批量下单、改单、减量、撤单、批量撤单、全撤、跨分片资金划转。需先关联 kalshi 技能并显式勾选。",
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

// NormalizeEnv returns "demo" or "prod". Empty defaults to "prod".
func NormalizeEnv(raw string) (string, bool) {
	switch raw {
	case "", EnvProd:
		return EnvProd, true
	case EnvDemo:
		return EnvDemo, true
	default:
		return "", false
	}
}
