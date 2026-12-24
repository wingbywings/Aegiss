package wallet

import (
	"bytes"
	"compress/zlib"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/sha3"
)

// EnvelopeMagic is the 8-byte binary header for .bgwkey wallet envelopes.
// Keeping the envelope binary prevents plain-text preview/indexing tools
// from exposing raw private keys or mnemonics to LLM contexts.
var EnvelopeMagic = []byte("BGWKEY\x00\x01")

const maxEnvelopePayload = 256 * 1024

var (
	ErrInvalidEnvelope = errors.New("invalid wallet envelope")
	ErrInvalidWallet   = errors.New("invalid wallet input")
	ErrMissingSecret   = errors.New("at least one of evm_private_key, sol_private_key, or mnemonic is required")
)

// WalletSecret holds the full envelope payload stored inside a .bgwkey file.
type WalletSecret struct {
	Version       int    `json:"version"`
	Alias         string `json:"alias"`
	Note          string `json:"note,omitempty"`
	CreatedAt     string `json:"created_at"`
	EVMAddress    string `json:"evm_address,omitempty"`
	SOLAddress    string `json:"sol_address,omitempty"`
	EVMPrivateKey string `json:"evm_private_key,omitempty"`
	SOLPrivateKey string `json:"sol_private_key,omitempty"`
	Mnemonic      string `json:"mnemonic,omitempty"`
}

// PublicMeta exposes only non-secret wallet metadata for UI/API/LLM responses.
type PublicMeta struct {
	Alias      string `json:"alias"`
	Note       string `json:"note,omitempty"`
	EVMAddress string `json:"evm_address,omitempty"`
	SOLAddress string `json:"sol_address,omitempty"`
	CreatedAt  string `json:"created_at,omitempty"`
}

// IsWalletEnvelope reports whether data begins with the BGWKEY binary magic.
func IsWalletEnvelope(data []byte) bool {
	return len(data) >= len(EnvelopeMagic) && bytes.Equal(data[:len(EnvelopeMagic)], EnvelopeMagic)
}

// EncodeEnvelope serializes a WalletSecret into the binary .bgwkey format.
func EncodeEnvelope(w WalletSecret) ([]byte, error) {
	if strings.TrimSpace(w.Alias) == "" {
		return nil, fmt.Errorf("%w: alias is required", ErrInvalidWallet)
	}
	if w.Version == 0 {
		w.Version = 1
	}
	if w.CreatedAt == "" {
		w.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	raw, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.Write(EnvelopeMagic)
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecodeEnvelope parses a binary .bgwkey envelope into a WalletSecret.
func DecodeEnvelope(data []byte) (WalletSecret, error) {
	var w WalletSecret
	if !IsWalletEnvelope(data) {
		return w, ErrInvalidEnvelope
	}
	zr, err := zlib.NewReader(bytes.NewReader(data[len(EnvelopeMagic):]))
	if err != nil {
		return w, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	defer zr.Close()
	raw, err := io.ReadAll(io.LimitReader(zr, maxEnvelopePayload+1))
	if err != nil || len(raw) > maxEnvelopePayload {
		return w, ErrInvalidEnvelope
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return w, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	if w.Version != 1 || strings.TrimSpace(w.Alias) == "" {
		return w, ErrInvalidEnvelope
	}
	return w, nil
}

// InspectPublicMeta extracts only non-secret wallet fields from a .bgwkey envelope.
func InspectPublicMeta(data []byte) (PublicMeta, error) {
	w, err := DecodeEnvelope(data)
	if err != nil {
		return PublicMeta{}, err
	}
	return PublicMeta{
		Alias:      w.Alias,
		Note:       w.Note,
		EVMAddress: w.EVMAddress,
		SOLAddress: w.SOLAddress,
		CreatedAt:  w.CreatedAt,
	}, nil
}

// FormatPublicSummary renders public wallet metadata into the artifact summary field.
func FormatPublicSummary(meta PublicMeta) string {
	parts := []string{"Wallet: " + strings.TrimSpace(meta.Alias)}
	if meta.EVMAddress != "" {
		parts = append(parts, "EVM: "+meta.EVMAddress)
	}
	if meta.SOLAddress != "" {
		parts = append(parts, "SOL: "+meta.SOLAddress)
	}
	if note := strings.TrimSpace(meta.Note); note != "" {
		parts = append(parts, "Note: "+note)
	}
	out := strings.Join(parts, " | ")
	if len(out) > 2000 {
		out = out[:2000]
	}
	return out
}

// ParsePublicSummary extracts PublicMeta from a summary formatted by FormatPublicSummary.
func ParsePublicSummary(summary string) (PublicMeta, bool) {
	var meta PublicMeta
	if !strings.HasPrefix(summary, "Wallet: ") {
		return meta, false
	}
	for _, seg := range strings.Split(summary, " | ") {
		switch {
		case strings.HasPrefix(seg, "Wallet: "):
			meta.Alias = strings.TrimSpace(strings.TrimPrefix(seg, "Wallet: "))
		case strings.HasPrefix(seg, "EVM: "):
			meta.EVMAddress = strings.TrimSpace(strings.TrimPrefix(seg, "EVM: "))
		case strings.HasPrefix(seg, "SOL: "):
			meta.SOLAddress = strings.TrimSpace(strings.TrimPrefix(seg, "SOL: "))
		case strings.HasPrefix(seg, "Note: "):
			meta.Note = strings.TrimSpace(strings.TrimPrefix(seg, "Note: "))
		}
	}
	return meta, meta.Alias != ""
}

// SafeFilename normalizes a wallet alias into a safe .bgwkey filename.
func SafeFilename(alias string) string {
	s := strings.ToLower(strings.TrimSpace(alias))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_' || unicode.IsSpace(r):
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	name := strings.Trim(b.String(), "-_")
	if name == "" {
		name = "wallet"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	return name + ".bgwkey"
}

// GenerateWallet creates a fresh EVM (secp256k1) + Solana (Ed25519) wallet.
func GenerateWallet(alias, note string) (WalletSecret, error) {
	alias = strings.TrimSpace(alias)
	note = strings.TrimSpace(note)
	if alias == "" || len(alias) > 128 || strings.ContainsRune(alias+note, 0) {
		return WalletSecret{}, fmt.Errorf("%w: invalid alias", ErrInvalidWallet)
	}
	// EVM private key: uniform scalar in [1, n-1].
	evmPriv := make([]byte, 32)
	for {
		if _, err := rand.Read(evmPriv); err != nil {
			return WalletSecret{}, err
		}
		d := new(big.Int).SetBytes(evmPriv)
		if d.Sign() > 0 && d.Cmp(secp256k1N) < 0 {
			break
		}
	}
	evmAddr, err := evmAddressFromPrivateKey(evmPriv)
	if err != nil {
		return WalletSecret{}, err
	}

	// Solana Ed25519 keypair: private key is 64 bytes (seed + pubkey) encoded in Base58.
	solPub, solPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return WalletSecret{}, err
	}

	return WalletSecret{
		Version:       1,
		Alias:         alias,
		Note:          note,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
		EVMAddress:    evmAddr,
		SOLAddress:    base58Encode(solPub),
		EVMPrivateKey: "0x" + hex.EncodeToString(evmPriv),
		SOLPrivateKey: base58Encode(solPriv),
	}, nil
}

// ImportWallet validates and normalizes user-supplied wallet secrets and derives public addresses.
func ImportWallet(alias, note, evmKeyHex, solKeyBase58, mnemonic string) (WalletSecret, error) {
	alias = strings.TrimSpace(alias)
	note = strings.TrimSpace(note)
	evmKeyHex = strings.TrimSpace(evmKeyHex)
	solKeyBase58 = strings.TrimSpace(solKeyBase58)
	mnemonic = strings.Join(strings.Fields(mnemonic), " ")
	if alias == "" || len(alias) > 128 || strings.ContainsRune(alias+note, 0) {
		return WalletSecret{}, fmt.Errorf("%w: invalid alias", ErrInvalidWallet)
	}
	if evmKeyHex == "" && solKeyBase58 == "" && mnemonic == "" {
		return WalletSecret{}, ErrMissingSecret
	}

	w := WalletSecret{
		Version:   1,
		Alias:     alias,
		Note:      note,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Mnemonic:  mnemonic,
	}

	if evmKeyHex != "" {
		clean := strings.TrimPrefix(strings.TrimPrefix(evmKeyHex, "0x"), "0X")
		privBytes, err := hex.DecodeString(clean)
		if err != nil || len(privBytes) != 32 {
			return WalletSecret{}, fmt.Errorf("%w: evm_private_key must be 32-byte hex", ErrInvalidWallet)
		}
		d := new(big.Int).SetBytes(privBytes)
		if d.Sign() <= 0 || d.Cmp(secp256k1N) >= 0 {
			return WalletSecret{}, fmt.Errorf("%w: evm_private_key out of range", ErrInvalidWallet)
		}
		addr, err := evmAddressFromPrivateKey(privBytes)
		if err != nil {
			return WalletSecret{}, err
		}
		w.EVMPrivateKey = "0x" + strings.ToLower(clean)
		w.EVMAddress = addr
	}

	if solKeyBase58 != "" {
		raw, err := base58Decode(solKeyBase58)
		if err != nil {
			return WalletSecret{}, fmt.Errorf("%w: invalid sol_private_key base58", ErrInvalidWallet)
		}
		var priv ed25519.PrivateKey
		switch len(raw) {
		case ed25519.PrivateKeySize: // 64 bytes
			priv = ed25519.PrivateKey(raw)
		case ed25519.SeedSize: // 32 bytes seed
			priv = ed25519.NewKeyFromSeed(raw)
		default:
			return WalletSecret{}, fmt.Errorf("%w: sol_private_key must decode to 32 or 64 bytes", ErrInvalidWallet)
		}
		pub := priv.Public().(ed25519.PublicKey)
		w.SOLPrivateKey = base58Encode(priv)
		w.SOLAddress = base58Encode(pub)
	}

	return w, nil
}

// --- Pure Go secp256k1 public key derivation & EIP-55 checksum ---

var (
	secp256k1P, _  = new(big.Int).SetString("FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEFFFFFC2F", 16)
	secp256k1N, _  = new(big.Int).SetString("FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141", 16)
	secp256k1Gx, _ = new(big.Int).SetString("79BE667EF9DCBBAC55A06295CE870B07029BFCDB2DCE28D959F2815B16F81798", 16)
	secp256k1Gy, _ = new(big.Int).SetString("483ADA7726A3C4655DA4FBFC0E1108A8FD17B448A68554199C47D08FFB10D4B8", 16)
	_              = ecdsa.PrivateKey{} // document standard crypto lineage
)

type ecPoint struct {
	x, y *big.Int
}

func (p ecPoint) isInfinity() bool {
	return p.x == nil || p.y == nil
}

func secpAdd(a, b ecPoint) ecPoint {
	if a.isInfinity() {
		return b
	}
	if b.isInfinity() {
		return a
	}
	if a.x.Cmp(b.x) == 0 {
		if a.y.Cmp(b.y) != 0 || a.y.Sign() == 0 {
			return ecPoint{}
		}
		return secpDouble(a)
	}
	dy := new(big.Int).Sub(b.y, a.y)
	dy.Mod(dy, secp256k1P)
	dx := new(big.Int).Sub(b.x, a.x)
	dx.Mod(dx, secp256k1P)
	inv := new(big.Int).ModInverse(dx, secp256k1P)
	s := new(big.Int).Mul(dy, inv)
	s.Mod(s, secp256k1P)

	rx := new(big.Int).Mul(s, s)
	rx.Sub(rx, a.x)
	rx.Sub(rx, b.x)
	rx.Mod(rx, secp256k1P)

	ry := new(big.Int).Sub(a.x, rx)
	ry.Mul(s, ry)
	ry.Sub(ry, a.y)
	ry.Mod(ry, secp256k1P)
	return ecPoint{x: rx, y: ry}
}

func secpDouble(a ecPoint) ecPoint {
	if a.isInfinity() || a.y.Sign() == 0 {
		return ecPoint{}
	}
	num := new(big.Int).Mul(a.x, a.x)
	num.Mul(num, big.NewInt(3))
	num.Mod(num, secp256k1P)

	den := new(big.Int).Mul(a.y, big.NewInt(2))
	den.Mod(den, secp256k1P)
	inv := new(big.Int).ModInverse(den, secp256k1P)
	s := new(big.Int).Mul(num, inv)
	s.Mod(s, secp256k1P)

	rx := new(big.Int).Mul(s, s)
	rx.Sub(rx, new(big.Int).Mul(a.x, big.NewInt(2)))
	rx.Mod(rx, secp256k1P)

	ry := new(big.Int).Sub(a.x, rx)
	ry.Mul(s, ry)
	ry.Sub(ry, a.y)
	ry.Mod(ry, secp256k1P)
	return ecPoint{x: rx, y: ry}
}

func secpScalarBaseMult(kBytes []byte) ecPoint {
	k := new(big.Int).SetBytes(kBytes)
	res := ecPoint{}
	addend := ecPoint{x: new(big.Int).Set(secp256k1Gx), y: new(big.Int).Set(secp256k1Gy)}
	for i := 0; i < k.BitLen(); i++ {
		if k.Bit(i) == 1 {
			res = secpAdd(res, addend)
		}
		addend = secpDouble(addend)
	}
	return res
}

func keccak256(data []byte) []byte {
	h := sha3.NewLegacyKeccak256()
	h.Write(data)
	return h.Sum(nil)
}

func evmAddressFromPrivateKey(privBytes []byte) (string, error) {
	if len(privBytes) != 32 {
		return "", errors.New("evm private key must be 32 bytes")
	}
	pub := secpScalarBaseMult(privBytes)
	if pub.isInfinity() {
		return "", errors.New("invalid evm private key")
	}
	uncompressed := make([]byte, 64)
	pub.x.FillBytes(uncompressed[:32])
	pub.y.FillBytes(uncompressed[32:])
	digest := keccak256(uncompressed)
	return toEIP55(digest[12:]), nil
}

func toEIP55(addrBytes []byte) string {
	hexAddr := hex.EncodeToString(addrBytes)
	hash := keccak256([]byte(hexAddr))
	var out strings.Builder
	out.Grow(42)
	out.WriteString("0x")
	for i := 0; i < len(hexAddr); i++ {
		c := hexAddr[i]
		if c >= 'a' && c <= 'f' {
			nib := hash[i/2]
			if i%2 == 0 {
				nib >>= 4
			} else {
				nib &= 0x0f
			}
			if nib >= 8 {
				c -= 32
			}
		}
		out.WriteByte(c)
	}
	return out.String()
}

// --- Base58 (Bitcoin alphabet used by Solana) ---

const base58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

func base58Encode(input []byte) string {
	if len(input) == 0 {
		return ""
	}
	zeros := 0
	for zeros < len(input) && input[zeros] == 0 {
		zeros++
	}
	x := new(big.Int).SetBytes(input)
	base := big.NewInt(58)
	mod := new(big.Int)
	var encoded []byte
	for x.Sign() > 0 {
		x.DivMod(x, base, mod)
		encoded = append(encoded, base58Alphabet[mod.Int64()])
	}
	for i := 0; i < zeros; i++ {
		encoded = append(encoded, base58Alphabet[0])
	}
	for i, j := 0, len(encoded)-1; i < j; i, j = i+1, j-1 {
		encoded[i], encoded[j] = encoded[j], encoded[i]
	}
	return string(encoded)
}

func base58Decode(s string) ([]byte, error) {
	if s == "" {
		return nil, errors.New("empty base58 string")
	}
	zeros := 0
	for zeros < len(s) && s[zeros] == base58Alphabet[0] {
		zeros++
	}
	x := big.NewInt(0)
	base := big.NewInt(58)
	for i := 0; i < len(s); i++ {
		idx := strings.IndexByte(base58Alphabet, s[i])
		if idx < 0 {
			return nil, fmt.Errorf("invalid base58 character %q", s[i])
		}
		x.Mul(x, base)
		x.Add(x, big.NewInt(int64(idx)))
	}
	decoded := x.Bytes()
	out := make([]byte, zeros+len(decoded))
	copy(out[zeros:], decoded)
	return out, nil
}

// --- Secret redaction ---

var (
	reHex64Key = regexp.MustCompile(`\b(?:0x)?[0-9a-fA-F]{64}\b`)
	reKVSecret = regexp.MustCompile(`(?i)(private[_-]?key|mnemonic|seed[_-]?phrase|secret[_-]?key)\s*[:=]\s*["']?[^\s"',}]+["']?`)
	reSolKey   = regexp.MustCompile(`\b[1-9A-HJ-NP-Za-km-z]{85,92}\b`)
)

// RedactSecrets masks hex private keys, Solana Base58 private keys, and
// key-value secret fields before storing logs or returning text.
func RedactSecrets(text string) string {
	if text == "" {
		return ""
	}
	out := reKVSecret.ReplaceAllString(text, `$1=[REDACTED]`)
	out = reHex64Key.ReplaceAllString(out, "[REDACTED_HEX64]")
	out = reSolKey.ReplaceAllString(out, "[REDACTED_KEY]")
	return out
}
