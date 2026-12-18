package projectarchive

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestArchiveUsesAuthenticatedFreshNonces(t *testing.T) {
	key, err := ParseKey(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"format":"aegiss.project.summary.v1","project":{"name":"sample"}}`)
	first, err := key.Seal(data)
	if err != nil {
		t.Fatal(err)
	}
	second, err := key.Seal(data)
	if err != nil || bytes.Equal(first, second) || bytes.Contains(first, data) {
		t.Fatal("archive encryption did not conceal the summary or repeat sealing reused the envelope")
	}
	decrypted, err := key.Open(first)
	if err != nil || !bytes.Equal(data, decrypted) {
		t.Fatal("valid archive did not authenticate", err)
	}
	first[len(first)-1] ^= 0x80
	if _, err := key.Open(first); err == nil {
		t.Fatal("modified archive authenticated")
	}
}
