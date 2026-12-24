package kalshi

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/wallet"
)

const (
	KeyTypeEd25519 = "ed25519"
	KeyTypeRSA     = "rsa"
)

var rePEMPrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)

// CredentialPayload is the JSON schema stored inside Aegiss's AES-256-GCM vault
// under purpose "kalshi.api_key".
type CredentialPayload struct {
	Env           string `json:"env"`
	APIKeyID      string `json:"api_key_id"`
	PrivateKeyPEM string `json:"private_key_pem"`
}

// ParsedCredential holds validated key material in memory for request signing.
// Call Clear() promptly when finished.
type ParsedCredential struct {
	Env      string
	APIKeyID string
	KeyType  string
	Signer   crypto.Signer
	edKey    ed25519.PrivateKey
	rsaKey   *rsa.PrivateKey
}

// Clear wipes in-memory private key bytes where Go exposes them directly.
func (c *ParsedCredential) Clear() {
	if c == nil {
		return
	}
	if len(c.edKey) > 0 {
		clear(c.edKey)
		c.edKey = nil
	}
	if c.rsaKey != nil {
		if c.rsaKey.D != nil {
			c.rsaKey.D.SetInt64(0)
		}
		for _, p := range c.rsaKey.Primes {
			if p != nil {
				p.SetInt64(0)
			}
		}
		c.rsaKey = nil
	}
	c.Signer = nil
	c.APIKeyID = ""
}

// ParseCredentialPayload validates and parses a stored Kalshi credential JSON payload.
func ParseCredentialPayload(raw []byte) (*ParsedCredential, error) {
	if len(raw) == 0 {
		return nil, errors.New("kalshi credential payload is empty")
	}
	var p CredentialPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, errors.New("kalshi credential must be valid JSON with env, api_key_id, and private_key_pem")
	}
	env := strings.ToLower(strings.TrimSpace(p.Env))
	if env != EnvDemo && env != EnvProd {
		return nil, fmt.Errorf("kalshi credential env must be %q or %q", EnvDemo, EnvProd)
	}
	apiKeyID := strings.TrimSpace(p.APIKeyID)
	if apiKeyID == "" {
		return nil, errors.New("kalshi credential api_key_id is required")
	}
	if strings.ContainsAny(apiKeyID, " \t\r\n\x00") {
		return nil, errors.New("kalshi credential api_key_id must not contain whitespace or control characters")
	}
	pemText := strings.TrimSpace(p.PrivateKeyPEM)
	if pemText == "" {
		return nil, errors.New("kalshi credential private_key_pem is required")
	}
	// Handle escaped newlines submitted by single-line JSON tools.
	if !strings.Contains(pemText, "\n") && strings.Contains(pemText, `\n`) {
		pemText = strings.ReplaceAll(pemText, `\n`, "\n")
	}

	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, errors.New("kalshi credential private_key_pem is not a valid PEM block")
	}
	defer clear(block.Bytes)

	out := &ParsedCredential{
		Env:      env,
		APIKeyID: apiKeyID,
	}

	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("invalid PKCS#1 RSA private key: %w", err)
		}
		out.KeyType = KeyTypeRSA
		out.rsaKey = key
		out.Signer = key
		return out, nil
	case "PRIVATE KEY":
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("invalid PKCS#8 private key: %w", err)
		}
		switch k := parsed.(type) {
		case ed25519.PrivateKey:
			out.KeyType = KeyTypeEd25519
			out.edKey = k
			out.Signer = k
			return out, nil
		case *rsa.PrivateKey:
			out.KeyType = KeyTypeRSA
			out.rsaKey = k
			out.Signer = k
			return out, nil
		default:
			return nil, fmt.Errorf("unsupported PKCS#8 key type %T (expected Ed25519 or RSA)", parsed)
		}
	default:
		return nil, fmt.Errorf("unsupported PEM block type %q (expected PRIVATE KEY or RSA PRIVATE KEY)", block.Type)
	}
}

// MaskAPIKeyID masks an API key ID for safe display in UI and audit logs.
func MaskAPIKeyID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if len(id) <= 8 {
		return "****"
	}
	return id[:4] + "****" + id[len(id)-4:]
}

// RedactSecrets masks multiline PEM blocks, extra secret literals, and wallet secret patterns.
func RedactSecrets(text string, extras ...string) string {
	if text == "" {
		return ""
	}
	out := rePEMPrivateKey.ReplaceAllString(text, "[REDACTED_PEM]")
	for _, secret := range extras {
		if len(secret) >= 4 {
			out = strings.ReplaceAll(out, secret, "[REDACTED]")
		}
	}
	return wallet.RedactSecrets(out)
}

// AccountSummary contains non-secret metadata about a configured Kalshi credential.
type AccountSummary struct {
	ID      int64  `json:"credential_id"`
	Name    string `json:"name"`
	Version int64  `json:"version"`
}

// CredentialResolver decouples internal/kalshi from db/runstore.
type CredentialResolver interface {
	ListKalshiAccounts(ctx context.Context, projectID int64) ([]AccountSummary, error)
	ResolveKalshiCredential(ctx context.Context, projectID, id, version int64) (*credential.Secret, error)
}
