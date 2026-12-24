package wallet

import (
	"strings"
	"testing"
)

func TestGenerateAndEnvelopeRoundTrip(t *testing.T) {
	w, err := GenerateWallet("Research Main", "small study fund")
	if err != nil {
		t.Fatalf("GenerateWallet: %v", err)
	}
	if !strings.HasPrefix(w.EVMAddress, "0x") || len(w.EVMAddress) != 42 {
		t.Fatalf("invalid EVM address: %q", w.EVMAddress)
	}
	if len(w.SOLAddress) < 32 || len(w.SOLAddress) > 44 {
		t.Fatalf("invalid SOL address: %q", w.SOLAddress)
	}
	raw, err := EncodeEnvelope(w)
	if err != nil {
		t.Fatalf("EncodeEnvelope: %v", err)
	}
	if !IsWalletEnvelope(raw) {
		t.Fatal("expected IsWalletEnvelope to be true")
	}
	// Envelope must not contain raw private key bytes in plain text.
	if strings.Contains(string(raw), w.EVMPrivateKey[2:]) {
		t.Fatal("envelope leaked plain text EVM private key")
	}
	meta, err := InspectPublicMeta(raw)
	if err != nil {
		t.Fatalf("InspectPublicMeta: %v", err)
	}
	if meta.Alias != "Research Main" || meta.EVMAddress != w.EVMAddress || meta.SOLAddress != w.SOLAddress {
		t.Fatalf("unexpected public meta: %+v", meta)
	}
	decoded, err := DecodeEnvelope(raw)
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v", err)
	}
	if decoded.EVMPrivateKey != w.EVMPrivateKey || decoded.SOLPrivateKey != w.SOLPrivateKey {
		t.Fatal("decoded secrets mismatch")
	}

	summary := FormatPublicSummary(meta)
	parsed, ok := ParsePublicSummary(summary)
	if !ok || parsed.Alias != meta.Alias || parsed.EVMAddress != meta.EVMAddress || parsed.SOLAddress != meta.SOLAddress {
		t.Fatalf("ParsePublicSummary mismatch: %q -> %+v (%v)", summary, parsed, ok)
	}
}

func TestImportWalletKnownEVMVector(t *testing.T) {
	// Well-known test private key (Hardhat/Anvil #0 — never used for real funds).
	const testPriv = "0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80"
	const expectedAddr = "0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266"

	w, err := ImportWallet("anvil-test", "test vector", testPriv, "", "")
	if err != nil {
		t.Fatalf("ImportWallet: %v", err)
	}
	if w.EVMAddress != expectedAddr {
		t.Fatalf("EVM address mismatch: got %s want %s", w.EVMAddress, expectedAddr)
	}
}

func TestSafeFilenameAndRedaction(t *testing.T) {
	if got := SafeFilename("  Research Wallet #1 "); got != "research-wallet-1.bgwkey" {
		t.Fatalf("unexpected SafeFilename: %q", got)
	}
	secret := "private_key=0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80"
	redacted := RedactSecrets(secret)
	if strings.Contains(redacted, "ac0974be") {
		t.Fatalf("RedactSecrets failed to mask private key: %q", redacted)
	}
}
