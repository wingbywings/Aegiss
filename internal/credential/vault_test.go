package credential

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func testVaultKey(t *testing.T) *Vault {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	v, err := FromKey(base64.StdEncoding.EncodeToString(raw))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestVaultSealAndOpenString(t *testing.T) {
	v := testVaultKey(t)
	other := testVaultKey(t)

	sealed, err := v.SealString("llm_profile.api_key", "sk-secret-value-1234")
	if err != nil {
		t.Fatalf("SealString failed: %v", err)
	}
	if !IsEncryptedString(sealed) || strings.Contains(sealed, "sk-secret-value") {
		t.Fatalf("unexpected sealed output: %q", sealed)
	}

	got, err := v.OpenString("llm_profile.api_key", sealed)
	if err != nil || got != "sk-secret-value-1234" {
		t.Fatalf("OpenString got (%q, %v), want plaintext", got, err)
	}

	// Wrong purpose AAD must fail
	if _, err := v.OpenString("mcp_server.env:TOKEN", sealed); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("wrong purpose should return ErrUnreadable, got %v", err)
	}

	// Wrong key must fail
	if _, err := other.OpenString("llm_profile.api_key", sealed); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("wrong key should return ErrUnreadable, got %v", err)
	}

	// Tampered ciphertext must fail
	tampered := sealed[:len(sealed)-2] + "AA"
	if _, err := v.OpenString("llm_profile.api_key", tampered); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("tampered ciphertext should return ErrUnreadable, got %v", err)
	}

	// Nil vault rejects encrypted payload
	var nilVault *Vault
	if _, err := nilVault.OpenString("llm_profile.api_key", sealed); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("nil vault should reject encrypted payload, got %v", err)
	}

	// Legacy plaintext passes through transparently
	plain, err := nilVault.OpenString("llm_profile.api_key", "legacy-cleartext")
	if err != nil || plain != "legacy-cleartext" {
		t.Fatalf("legacy plaintext got (%q, %v)", plain, err)
	}
}
