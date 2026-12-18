package llmrec

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/credential"
)

func TestRecordingSnapshotRedactsCredential(t *testing.T) {
	marker := "qa-marker/\"private=credential-test"
	vault, err := credential.FromKey(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	ref := credential.Reference{ProjectID: 1, ID: 2, Version: 3, Purpose: "service"}
	ciphertext, err := vault.Seal(ref, []byte(marker))
	if err != nil {
		t.Fatal(err)
	}
	secret, err := vault.Open(ref, ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	defer secret.Clear()
	tampered := ref
	tampered.Version++
	if _, err := vault.Open(tampered, ciphertext); err == nil {
		t.Fatal("ciphertext was not bound to version")
	}
	_, capture := NewCapture(context.Background())
	quoted, _ := json.Marshal(marker)
	variants := []string{marker, url.QueryEscape(marker), base64.StdEncoding.EncodeToString([]byte(marker)), string(quoted[1 : len(quoted)-1])}
	capture.SetRequest("request " + strings.Join(variants, " "))
	response := capture.TeeResponse(503, io.NopCloser(strings.NewReader("response "+strings.Join(variants, " "))))
	if _, err := io.Copy(io.Discard, response); err != nil {
		t.Fatal(err)
	}
	_ = response.Close()
	snapshot := capture.RedactedSnapshot(secret)
	if len(snapshot.Attempts) != 1 || !strings.Contains(snapshot.Request, "[REDACTED]") || !strings.Contains(snapshot.Attempts[0].Body, "[REDACTED]") {
		t.Fatal("redacted snapshot missing evidence")
	}
	for _, variant := range variants {
		if strings.Contains(snapshot.Request, variant) || strings.Contains(snapshot.Attempts[0].Body, variant) {
			t.Fatal("redacted snapshot exposed credential")
		}
	}
	if fmt.Sprintf("%s %v %#v", secret, secret, secret) != "[REDACTED] [REDACTED] [REDACTED]" {
		t.Fatal("formatting exposed credential")
	}
}
