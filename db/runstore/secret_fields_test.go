package runstore

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/wingbywings/Aegiss/internal/credential"
)

func newTestStoreVault(t *testing.T) *credential.Vault {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	v, err := credential.FromKey(base64.StdEncoding.EncodeToString(raw))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSecretFieldsWithVaultAndLegacyFallback(t *testing.T) {
	store := &AegissStore{}

	// Without vault, plaintext passes through unchanged
	stored, err := store.sealSecretField("llm_profile.api_key", "sk-plain")
	if err != nil || stored != "sk-plain" {
		t.Fatalf("nil vault seal got (%q, %v)", stored, err)
	}
	opened, err := store.openSecretField("llm_profile.api_key", "sk-plain")
	if err != nil || opened != "sk-plain" {
		t.Fatalf("nil vault open got (%q, %v)", opened, err)
	}

	// Empty string stays empty even with vault
	v1 := newTestStoreVault(t)
	store.SetVault(v1)
	if empty, err := store.sealSecretField("llm_profile.api_key", ""); err != nil || empty != "" {
		t.Fatalf("empty seal got (%q, %v)", empty, err)
	}

	// Sealed with vault is encrypted and decrypts back
	sealed, err := store.sealSecretField("llm_profile.api_key", "sk-secret-999")
	if err != nil || !credential.IsEncryptedString(sealed) {
		t.Fatalf("seal failed: %q err=%v", sealed, err)
	}
	plain, err := store.openSecretField("llm_profile.api_key", sealed)
	if err != nil || plain != "sk-secret-999" {
		t.Fatalf("open failed: %q err=%v", plain, err)
	}

	// Legacy plaintext still readable when vault is active
	legacy, err := store.openSecretField("llm_profile.api_key", "sk-legacy")
	if err != nil || legacy != "sk-legacy" {
		t.Fatalf("legacy open failed: %q err=%v", legacy, err)
	}

	// Wrong vault fails decryption
	store.SetVault(newTestStoreVault(t))
	if _, err := store.openSecretField("llm_profile.api_key", sealed); !errors.Is(err, credential.ErrUnreadable) {
		t.Fatalf("expected ErrUnreadable on wrong vault, got %v", err)
	}
}

func TestMCPEnvEncryptionAndKeyBinding(t *testing.T) {
	store := &AegissStore{}
	store.SetVault(newTestStoreVault(t))

	env := map[string]string{
		"API_TOKEN": "tok-abc",
		"EMPTY":     "",
	}
	sealed, err := store.sealMCPEnv(env)
	if err != nil {
		t.Fatalf("sealMCPEnv failed: %v", err)
	}
	if !credential.IsEncryptedString(sealed["API_TOKEN"]) {
		t.Fatalf("expected encrypted API_TOKEN, got %q", sealed["API_TOKEN"])
	}
	if sealed["EMPTY"] != "" {
		t.Fatalf("expected empty value to remain empty, got %q", sealed["EMPTY"])
	}
	// Original input map must not be mutated
	if env["API_TOKEN"] != "tok-abc" {
		t.Fatal("sealMCPEnv mutated caller map")
	}

	opened, err := store.openMCPEnv(sealed)
	if err != nil {
		t.Fatalf("openMCPEnv failed: %v", err)
	}
	if opened["API_TOKEN"] != "tok-abc" || opened["EMPTY"] != "" {
		t.Fatalf("unexpected opened env: %+v", opened)
	}

	// Swapping ciphertext to another env key must fail AAD check
	swapped := map[string]string{"OTHER_KEY": sealed["API_TOKEN"]}
	if _, err := store.openMCPEnv(swapped); !errors.Is(err, credential.ErrUnreadable) {
		t.Fatalf("expected ErrUnreadable when env key changed, got %v", err)
	}
}
