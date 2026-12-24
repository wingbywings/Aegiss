package kalshi

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"
	"time"
)

func generateTestEd25519PEM(t *testing.T) (ed25519.PublicKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal pkcs8 ed25519: %v", err)
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	return pub, string(block)
}

func generateTestRSAPEM(t *testing.T) (*rsa.PublicKey, string) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa: %v", err)
	}
	der := x509.MarshalPKCS1PrivateKey(priv)
	block := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der})
	return &priv.PublicKey, string(block)
}

func TestSignRequestEd25519AndQueryStripping(t *testing.T) {
	pub, pemKey := generateTestEd25519PEM(t)
	payload, err := json.Marshal(CredentialPayload{
		Env:           EnvDemo,
		APIKeyID:      "test-key-ed25519-1234",
		PrivateKeyPEM: pemKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	cred, err := ParseCredentialPayload(payload)
	if err != nil {
		t.Fatalf("ParseCredentialPayload: %v", err)
	}
	defer cred.Clear()
	if cred.KeyType != KeyTypeEd25519 || cred.Env != EnvDemo {
		t.Fatalf("unexpected cred metadata: %+v", cred)
	}

	now := time.UnixMilli(1700000000123)
	headers, err := SignRequest(cred, "get", "/trade-api/v2/portfolio/orders?status=resting&limit=10", now)
	if err != nil {
		t.Fatalf("SignRequest: %v", err)
	}
	if headers["KALSHI-ACCESS-KEY"] != "test-key-ed25519-1234" {
		t.Fatalf("unexpected key header: %s", headers["KALSHI-ACCESS-KEY"])
	}
	if headers["KALSHI-ACCESS-TIMESTAMP"] != "1700000000123" {
		t.Fatalf("unexpected timestamp header: %s", headers["KALSHI-ACCESS-TIMESTAMP"])
	}
	sig, err := base64.StdEncoding.DecodeString(headers["KALSHI-ACCESS-SIGNATURE"])
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	expectedMsg := []byte("1700000000123GET/trade-api/v2/portfolio/orders")
	if !ed25519.Verify(pub, expectedMsg, sig) {
		t.Fatal("ed25519 signature did not verify against query-stripped message")
	}
}

func TestSignRequestRSAPSS(t *testing.T) {
	pub, pemKey := generateTestRSAPEM(t)
	payload, err := json.Marshal(CredentialPayload{
		Env:           EnvProd,
		APIKeyID:      "test-key-rsa-5678",
		PrivateKeyPEM: pemKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	cred, err := ParseCredentialPayload(payload)
	if err != nil {
		t.Fatalf("ParseCredentialPayload: %v", err)
	}
	defer cred.Clear()
	if cred.KeyType != KeyTypeRSA || cred.Env != EnvProd {
		t.Fatalf("unexpected cred metadata: %+v", cred)
	}

	now := time.UnixMilli(1700000000999)
	headers, err := SignRequest(cred, "POST", "/trade-api/v2/portfolio/events/orders", now)
	if err != nil {
		t.Fatalf("SignRequest: %v", err)
	}
	sig, err := base64.StdEncoding.DecodeString(headers["KALSHI-ACCESS-SIGNATURE"])
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	sum := sha256.Sum256([]byte("1700000000999POST/trade-api/v2/portfolio/events/orders"))
	if err := rsa.VerifyPSS(pub, crypto.SHA256, sum[:], sig, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}); err != nil {
		t.Fatalf("RSA-PSS signature verification failed: %v", err)
	}
}

func TestParseCredentialRejectsInvalid(t *testing.T) {
	_, pemKey := generateTestEd25519PEM(t)
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"bad json", "{"},
		{"bad env", `{"env":"staging","api_key_id":"abc","private_key_pem":"x"}`},
		{"empty key id", `{"env":"demo","api_key_id":"  ","private_key_pem":"x"}`},
		{"bad pem", `{"env":"demo","api_key_id":"abc","private_key_pem":"not-a-pem"}`},
		{"whitespace key id", `{"env":"demo","api_key_id":"a b","private_key_pem":` + mustJSON(pemKey) + `}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseCredentialPayload([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestRedactSecretsMasksPEMAndKeyID(t *testing.T) {
	_, pemKey := generateTestEd25519PEM(t)
	raw := "failed with key my-secret-api-key-9999 and body:\n" + pemKey
	out := RedactSecrets(raw, "my-secret-api-key-9999")
	if strings.Contains(out, "BEGIN PRIVATE KEY") || strings.Contains(out, "my-secret-api-key-9999") {
		t.Fatalf("secret leaked after redaction: %s", out)
	}
	if !strings.Contains(out, "[REDACTED_PEM]") || !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("expected redaction markers, got: %s", out)
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
