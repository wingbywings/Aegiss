package intercept

// Bash commands can resolve to arbitrary executables. Only native trading
// and wallet tools have a trusted execution boundary and are eligible for
// Turbo auto-allow (subject to enabled tool permissions and deny rules).
func IsTurboTradingCall(toolName string, _ []byte) bool {
	switch toolName {
	case "polymarket_market", "polymarket_portfolio", "polymarket_trade",
		"kalshi_market", "kalshi_portfolio", "kalshi_trade",
		"wdk_market", "wdk_portfolio", "wdk_trade", "wdk_wallet":
		return true
	}
	return false
}
