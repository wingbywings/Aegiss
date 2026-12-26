package intercept

import (
	"encoding/json"
	"strings"
)

var turboWDKAllowedSubcommands = map[string]bool{
	"list":           true,
	"address":        true,
	"balance":        true,
	"init":           true,
	"quote-transfer": true,
	"transfer":       true,
	"quote-swap":     true,
	"swap":           true,
	"quote-bridge":   true,
	"bridge":         true,
	"call":           true,
	"send-tx":        true,
	"sign-message":   true,
	"tx-status":      true,
	"audit-tail":     true,
}

// IsTurboTradingCall reports whether a tool call strictly targets one of the
// three authorized trading skill surfaces (Polymarket, Kalshi, or safe
// standalone Tether WDK `wdk-wallet` CLI commands).
func IsTurboTradingCall(toolName string, input []byte) bool {
	switch toolName {
	case "polymarket_market", "polymarket_portfolio", "polymarket_trade":
		return true
	case "kalshi_market", "kalshi_portfolio", "kalshi_trade":
		return true
	case "Bash":
		var in struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return false
		}
		return IsTurboWDKCommand(in.Command)
	default:
		return false
	}
}

// IsTurboWDKCommand validates that cmd consists strictly of one or more
// standalone `wdk-wallet` invocations with allowlisted subcommands, optional
// leading WDK_RPC_* env assignments, and no shell substitutions, heredocs,
// subshells, or file redirections.
func IsTurboWDKCommand(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return false
	}
	if len(extractSubstitutions(cmd)) > 0 || len(extractHeredocBodies(cmd)) > 0 {
		return false
	}
	if hasUnsafeUnquotedSyntax(cmd) {
		return false
	}
	// Replace benign unquoted standalone `2>&1` after validating unsafe syntax so
	// SplitShellCommands does not split on the `&` inside `2>&1`.
	normalized := stripBenignStderrToStdout(cmd)
	segs := SplitShellCommands(normalized)
	if len(segs) == 0 {
		return false
	}
	for _, seg := range segs {
		if !isSafeWDKSegment(seg) {
			return false
		}
	}
	return true
}

func stripBenignStderrToStdout(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	var quote byte
	escaped := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if escaped {
			b.WriteByte(c)
			escaped = false
			continue
		}
		if quote != 0 {
			if c == '\\' && quote == '"' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			b.WriteByte(c)
			continue
		}
		if c == '\\' {
			escaped = true
			b.WriteByte(c)
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			b.WriteByte(c)
			continue
		}
		if c == '2' && (i == 0 || strings.ContainsRune(" \t\r\n;|&", rune(src[i-1]))) &&
			i+3 < len(src) && src[i+1] == '>' && src[i+2] == '&' && src[i+3] == '1' &&
			(i+4 == len(src) || strings.ContainsRune(" \t\r\n;|&", rune(src[i+4]))) {
			i += 3
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func hasUnsafeUnquotedSyntax(src string) bool {
	var quote byte
	escaped := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if c == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '\'', '"':
			quote = c
		case '(', ')', '{', '}':
			return true
		case '<':
			return true
		case '>':
			// Allow only benign standalone stderr-to-stdout redirection (`2>&1`).
			if i > 0 && src[i-1] == '2' && (i == 1 || strings.ContainsRune(" \t\r\n;|&", rune(src[i-2]))) && i+2 < len(src) && src[i+1] == '&' && src[i+2] == '1' {
				if i+3 == len(src) || strings.ContainsRune(" \t\r\n;|&", rune(src[i+3])) {
					i += 2
					continue
				}
			}
			return true
		}
	}
	return quote != 0 || escaped
}

func isValidWDKRPCEnvAssignment(tok string) bool {
	key, _, ok := strings.Cut(tok, "=")
	if !ok || !strings.HasPrefix(key, "WDK_RPC_") || len(key) <= len("WDK_RPC_") {
		return false
	}
	for i := len("WDK_RPC_"); i < len(key); i++ {
		ch := key[i]
		isUpper := ch >= 'A' && ch <= 'Z'
		isDigit := ch >= '0' && ch <= '9'
		if !isUpper && !isDigit && ch != '_' {
			return false
		}
	}
	return true
}

func isSafeWDKSegment(seg string) bool {
	toks := shellWords(seg)
	if len(toks) == 0 {
		return false
	}
	// Strip optional trailing `2>&1` token if it wasn't attached directly.
	if toks[len(toks)-1] == "2>&1" {
		toks = toks[:len(toks)-1]
	}
	if len(toks) == 0 {
		return false
	}
	i := 0
	for i < len(toks) && strings.Contains(toks[i], "=") && !strings.HasPrefix(toks[i], "-") {
		if !isValidWDKRPCEnvAssignment(toks[i]) {
			return false
		}
		i++
	}
	if i >= len(toks) || baseCmd(toks[i]) != "wdk-wallet" {
		return false
	}
	rest := toks[i+1:]
	if len(rest) == 0 {
		return false
	}
	sub := strings.TrimSpace(rest[0])
	if sub == "export-backup" || !turboWDKAllowedSubcommands[sub] {
		return false
	}
	return true
}
