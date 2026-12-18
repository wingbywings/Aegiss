package settings

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestInstanceEmbeddingSettings(t *testing.T) {
	for _, f := range catalog {
		t.Setenv(f.Key, "")
		if strings.HasPrefix(f.Group, "EMBEDDING") && (f.Kind == "project" || f.Kind == "id") {
			t.Fatal("legacy field", f.Key)
		}
	}
	for _, p := range embeddingPrefixes {
		for _, suffix := range []string{"PROJECT", "CREDENTIAL_ID", "CREDENTIAL_VERSION"} {
			t.Setenv(p+suffix, "")
		}
		d := Document{Values: Values{p + "PROJECT": "3", p + "CREDENTIAL_ID": "4", p + "CREDENTIAL_VERSION": "1", p + "URL": "https://old"}}
		next, err := d.Patch(nil, Values{p + "URL": "http://127.0.0.1:8000", p + "API_KEY": "fixture-sensitive", p + "ALLOW_HTTP": "1"})
		if err != nil {
			t.Fatal(err)
		}
		values, snap := next.Resolve(nil)
		raw, _ := json.Marshal(snap)
		if strings.Contains(string(raw), "fixture-sensitive") || values[p+"PROJECT"] != "" || values[p+"CREDENTIAL_ID"] != "" || values[p+"API_KEY"] == "" {
			t.Fatal("instance key isolation")
		}
		for _, change := range []Values{{p + "URL": "https://other"}, {p + "CA_FILE": "/different"}} {
			if _, err := next.Patch(nil, change); err != ErrEmbeddingDestination {
				t.Fatal("retained authentication", err)
			}
		}
		if _, err := next.Patch(nil, Values{p + "PROJECT": "4"}); err != ErrInvalid {
			t.Fatal("accepted scoped binding")
		}
	}
}
