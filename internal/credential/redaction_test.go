package credential

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
)

func TestProjectRedactorMasksOverlappingAndEncodedSecrets(t *testing.T) {
	long := "private-fixture-!secret"
	var pattern Redactor
	pattern.Add(&Secret{value: []byte("private-fixture")})
	pattern.Add(&Secret{value: []byte(long)})
	redact := pattern.Build()
	encoded := base64.StdEncoding.EncodeToString([]byte(long))
	body, err := RedactJSONStrings([]byte(`{"value":"`+long+" "+encoded+" "+url.QueryEscape(long)+`","number":9007199254740993}`), redact)
	if err != nil || string(body) != `{"number":9007199254740993,"value":"[REDACTED] [REDACTED] [REDACTED]"}` {
		t.Fatalf("unexpected sanitized projection %s: %v", body, err)
	}
	if strings.Contains(redact(long), "!secret") {
		t.Fatal("shorter secret prevented redaction of the full marker")
	}
}
