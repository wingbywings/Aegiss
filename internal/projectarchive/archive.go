// Package projectarchive seals a sanitized project summary for offline storage.
package projectarchive

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
)

const Header = "AEGISS-PROJECT-SUMMARY\x00v1\x00"
const MaxBytes = 4 << 20

var ErrArchive = errors.New("invalid project summary archive or archive key")

type Key struct{ auth cipher.AEAD }

func ParseKey(encoded string) (*Key, error) {
	if encoded == "" {
		return nil, nil
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	defer clear(raw)
	if err != nil || len(raw) != 32 {
		return nil, ErrArchive
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	auth, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &Key{auth}, nil
}

func (k *Key) Seal(raw []byte) ([]byte, error) {
	if len(raw) < 1 || len(raw) > MaxBytes {
		return nil, ErrArchive
	}
	return k.auth.Seal([]byte(Header), nil, raw, []byte(Header)), nil
}

func (k *Key) Open(envelope []byte) ([]byte, error) {
	raw, ok := bytes.CutPrefix(envelope, []byte(Header))
	if !ok || len(raw) <= k.auth.Overhead() || len(raw) > MaxBytes+k.auth.Overhead() {
		return nil, ErrArchive
	}
	data, err := k.auth.Open(nil, nil, raw, []byte(Header))
	if err != nil {
		return nil, ErrArchive
	}
	return data, nil
}
