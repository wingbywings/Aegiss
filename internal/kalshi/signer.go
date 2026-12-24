package kalshi

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SignRequest generates Kalshi's three required authentication headers.
//
// fullURLPath MUST be the full URL path including the /trade-api/v2 prefix and
// MUST NOT contain query parameters.
func SignRequest(cred *ParsedCredential, method, fullURLPath string, now time.Time) (map[string]string, error) {
	if cred == nil || cred.Signer == nil || cred.APIKeyID == "" {
		return nil, errors.New("kalshi signing credential is incomplete")
	}
	if fullURLPath == "" {
		return nil, errors.New("kalshi signing path must not be empty")
	}
	// Defensive strip in case a caller passed a raw path+query.
	if idx := strings.IndexByte(fullURLPath, '?'); idx >= 0 {
		fullURLPath = fullURLPath[:idx]
	}
	if !strings.HasPrefix(fullURLPath, "/") {
		fullURLPath = "/" + fullURLPath
	}

	ts := strconv.FormatInt(now.UnixMilli(), 10)
	preSign := []byte(ts + strings.ToUpper(strings.TrimSpace(method)) + fullURLPath)

	var sig []byte
	var err error
	switch cred.KeyType {
	case KeyTypeEd25519:
		if len(cred.edKey) != ed25519.PrivateKeySize {
			return nil, errors.New("invalid Ed25519 private key size")
		}
		sig = ed25519.Sign(cred.edKey, preSign)
	case KeyTypeRSA:
		if cred.rsaKey == nil {
			return nil, errors.New("missing RSA private key")
		}
		sum := sha256.Sum256(preSign)
		sig, err = rsa.SignPSS(rand.Reader, cred.rsaKey, crypto.SHA256, sum[:], &rsa.PSSOptions{
			SaltLength: rsa.PSSSaltLengthEqualsHash,
		})
		if err != nil {
			return nil, fmt.Errorf("RSA-PSS sign failed: %w", err)
		}
	default:
		return nil, fmt.Errorf("unsupported kalshi key type %q", cred.KeyType)
	}

	return map[string]string{
		"KALSHI-ACCESS-KEY":       cred.APIKeyID,
		"KALSHI-ACCESS-TIMESTAMP": ts,
		"KALSHI-ACCESS-SIGNATURE": base64.StdEncoding.EncodeToString(sig),
	}, nil
}
