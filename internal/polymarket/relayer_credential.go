package polymarket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// RelayerCredentialPurpose is the Vault credential purpose storing a Polymarket Relayer API key.
const RelayerCredentialPurpose = "polymarket.relayer_api_key"

var reEVMAddress = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)

// RelayerCredential holds a Polymarket Relayer API key and optional owner EOA address in memory.
type RelayerCredential struct {
	APIKey  string `json:"api_key"`
	Address string `json:"address,omitempty"`
}

// Clear wipes in-memory credential fields.
func (c *RelayerCredential) Clear() {
	if c == nil {
		return
	}
	c.APIKey = ""
	c.Address = ""
}

// RelayerCredentialResolver looks up an optional project-scoped Polymarket Relayer API key.
type RelayerCredentialResolver interface {
	ResolvePolymarketRelayer(ctx context.Context, projectID int64) (*RelayerCredential, error)
}

// ParseRelayerCredentialPayload validates and parses a stored Relayer credential JSON payload.
func ParseRelayerCredentialPayload(raw []byte) (*RelayerCredential, error) {
	if len(raw) == 0 {
		return nil, errors.New("polymarket relayer credential payload is empty")
	}
	var c RelayerCredential
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, errors.New("polymarket relayer credential must be valid JSON with api_key and optional address")
	}
	c.APIKey = strings.TrimSpace(c.APIKey)
	if c.APIKey == "" {
		return nil, errors.New("polymarket relayer credential api_key is required")
	}
	if strings.ContainsAny(c.APIKey, " \t\r\n\x00") {
		return nil, errors.New("polymarket relayer credential api_key must not contain whitespace or control characters")
	}
	c.Address = strings.TrimSpace(c.Address)
	if c.Address != "" && !reEVMAddress.MatchString(c.Address) {
		return nil, fmt.Errorf("polymarket relayer credential address must be a 0x-prefixed 40-hex EVM address")
	}
	return &c, nil
}

// RedactRelayerKey replaces occurrences of the Relayer API key with [REDACTED].
func RedactRelayerKey(s, key string) string {
	if s == "" || len(key) < 6 {
		return s
	}
	return strings.ReplaceAll(s, key, "[REDACTED]")
}
