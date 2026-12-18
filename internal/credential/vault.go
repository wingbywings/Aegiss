// Package credential protects project-scoped connector secrets.
package credential

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
)

const MaxSize = 16 << 10
const redacted = "[REDACTED]"
const secretFieldPrefix = "enc:v1:"

var ErrUnreadable = errors.New("credential could not be decrypted")

// Reference pins a credential version and purpose inside a project.
type Reference struct {
	ProjectID int64
	ID        int64
	Version   int64
	Purpose   string
}

func (r Reference) valid() bool {
	return r.ProjectID > 0 && r.ID > 0 && r.Version > 0 && ValidPurpose(r.Purpose)
}

func ValidPurpose(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	for i, b := range []byte(value) {
		if b >= 'a' && b <= 'z' || b >= '0' && b <= '9' {
			continue
		}
		if i > 0 && (b == '.' || b == '_' || b == '-') {
			continue
		}
		return false
	}
	return true
}

type Vault struct {
	gcm        cipher.AEAD
	requestKey [sha256.Size]byte
}

// FromKey accepts a base64-encoded 32-byte key. An empty value disables the vault.
func FromKey(encoded string) (*Vault, error) {
	if encoded == "" {
		return nil, nil
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	defer clear(raw)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("credential key must be 32 bytes encoded as standard base64")
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	derived := hmac.New(sha256.New, raw)
	_, _ = derived.Write([]byte("aegiss/credentials/request-key/v1"))
	vault := &Vault{gcm: gcm}
	copy(vault.requestKey[:], derived.Sum(nil))
	return vault, nil
}

// CreateDigest binds idempotency to the submitted attributes without storing
// an unkeyed digest that could be used to guess a low-entropy value offline.
func (v *Vault) CreateDigest(name, purpose string, value []byte) [sha256.Size]byte {
	m := hmac.New(sha256.New, v.requestKey[:])
	metadata, _ := json.Marshal([2]string{name, purpose})
	_, _ = m.Write(metadata)
	_, _ = m.Write(value)
	var digest [sha256.Size]byte
	copy(digest[:], m.Sum(nil))
	return digest
}

func (v *Vault) Seal(ref Reference, value []byte) ([]byte, error) {
	if !ref.valid() || len(value) == 0 || len(value) > MaxSize {
		return nil, errors.New("invalid credential attributes or size")
	}
	return v.gcm.Seal(nil, nil, value, associatedData(ref)), nil
}

func (v *Vault) Open(ref Reference, ciphertext []byte) (*Secret, error) {
	if !ref.valid() || len(ciphertext) > MaxSize+v.gcm.Overhead() {
		return nil, ErrUnreadable
	}
	value, err := v.gcm.Open(nil, nil, ciphertext, associatedData(ref))
	if err != nil || len(value) == 0 {
		return nil, ErrUnreadable
	}
	return &Secret{value: value}, nil
}

func associatedData(ref Reference) []byte {
	data, _ := json.Marshal(ref)
	return append([]byte("aegiss/credential/v1\x00"), data...)
}

// IsEncryptedString reports whether stored carries the Vault field-encryption prefix.
func IsEncryptedString(stored string) bool {
	return strings.HasPrefix(stored, secretFieldPrefix)
}

// SealString encrypts a non-empty secret string bound to purpose using AES-256-GCM.
func (v *Vault) SealString(purpose, plaintext string) (string, error) {
	if v == nil || purpose == "" || len(plaintext) == 0 || len(plaintext) > MaxSize {
		return "", errors.New("invalid secret field or disabled vault")
	}
	aad := append([]byte("aegiss/secret-field/v1\x00"), purpose...)
	sealed := v.gcm.Seal(nil, nil, []byte(plaintext), aad)
	return secretFieldPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// OpenString decrypts a field sealed by SealString, or passes through legacy
// plaintext values that do not carry the encrypted prefix.
func (v *Vault) OpenString(purpose, stored string) (string, error) {
	if !IsEncryptedString(stored) {
		return stored, nil
	}
	if v == nil || purpose == "" {
		return "", ErrUnreadable
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(strings.TrimPrefix(stored, secretFieldPrefix))
	if err != nil || len(raw) > MaxSize+v.gcm.Overhead() {
		return "", ErrUnreadable
	}
	aad := append([]byte("aegiss/secret-field/v1\x00"), purpose...)
	plain, err := v.gcm.Open(nil, nil, raw, aad)
	if err != nil {
		return "", ErrUnreadable
	}
	defer clear(plain)
	return string(plain), nil
}

// Secret reveals its value only through Bytes. Callers should clear both
// copies as soon as the authorized connector call completes.
type Secret struct{ value []byte }

// FromSettings wraps an instance secret for the duration of a connector call.
func FromSettings(value string) *Secret { return &Secret{value: []byte(value)} }

func (s *Secret) Bytes() []byte              { return bytes.Clone(s.value) }
func (s *Secret) Clear()                     { clear(s.value); s.value = nil }
func (*Secret) String() string               { return redacted }
func (*Secret) GoString() string             { return redacted }
func (*Secret) MarshalJSON() ([]byte, error) { return json.Marshal(redacted) }

// Redact masks literal and commonly encoded representations in diagnostics.
func (s *Secret) Redact(text string) string {
	var pattern Redactor
	pattern.Add(s)
	return pattern.Build()(text)
}

type Redactor struct{ variants []string }

func (r *Redactor) Add(secret *Secret) {
	r.variants = append(r.variants, redactionVariants(secret.value)...)
}

func redactionVariants(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	value := string(raw)
	quoted, _ := json.Marshal(value)
	return []string{value, string(quoted[1 : len(quoted)-1]), url.QueryEscape(value), url.PathEscape(value),
		base64.StdEncoding.EncodeToString(raw), base64.RawStdEncoding.EncodeToString(raw),
		base64.URLEncoding.EncodeToString(raw), base64.RawURLEncoding.EncodeToString(raw)}
}

func (r *Redactor) Build() func(string) string {
	if len(r.variants) == 0 {
		return func(text string) string { return text }
	}
	slices.SortFunc(r.variants, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	replacements := make([]string, 0, 2*len(r.variants))
	for _, variant := range slices.Compact(r.variants) {
		replacements = append(replacements, variant, redacted)
	}
	clear(r.variants)
	r.variants = nil
	return strings.NewReplacer(replacements...).Replace
}
