package settings

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestCredentialKeyExclusiveCreation(t *testing.T) {
	f := File{Dir: t.TempDir()}
	var keys [10]string
	var wg sync.WaitGroup
	for i := range keys {
		wg.Go(func() {
			var err error
			keys[i], err = f.CredentialKey(true)
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	saved, err := f.CredentialKey(false)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := base64.StdEncoding.Strict().DecodeString(saved); err != nil || len(raw) != 32 {
		t.Fatal("unexpected key format")
	}
	for _, key := range keys {
		if key != saved {
			t.Fatal("concurrent starts used different keys")
		}
	}
	path := filepath.Join(f.Dir, ".credential-key")
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("expected a private file")
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CredentialKey(true); err == nil {
		t.Fatal("silently replaced a damaged key")
	}
}

func TestSchemaAndSecretPrecedence(t *testing.T) {
	keys := map[string]bool{}
	for _, field := range catalog {
		if keys[field.Key] {
			t.Fatalf("duplicate %s", field.Key)
		}
		keys[field.Key] = true
		t.Setenv(field.Key, "")
	}
	t.Setenv("AEGISS_LLM_PROVIDER", "gemini")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "test-env-secret")
	d := Document{Values: Values{"AEGISS_LLM_API_KEY": "test-web-secret", "AEGISS_LLM_PROXY": "http://test-web-secret@localhost", "AEGISS_CREDENTIAL_KEY": "test-web-secret"}}
	values, state := d.Resolve(nil)
	if values["AEGISS_LLM_API_KEY"] != "test-env-secret" {
		t.Fatal("provider key was not resolved")
	}
	raw, _ := json.Marshal(state)
	if bytes.Contains(raw, []byte("test-env-secret")) || bytes.Contains(raw, []byte("test-web-secret")) {
		t.Fatal("secret in snapshot")
	}
	for _, key := range []string{"AEGISS_LLM_API_KEY", "AEGISS_CREDENTIAL_KEY", "AEGISS_LOCAL_FILE_WORKER", "AEGISS_PG_DSN", "PATH"} {
		if _, err := d.Patch(nil, Values{key: ""}); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted write to %s", key)
		}
	}
}

func TestPatchValidationAndPathBoundary(t *testing.T) {
	for _, field := range catalog {
		t.Setenv(field.Key, "")
	}
	d := Document{Values: Values{"AEGISS_LLM_PROVIDER": "openai", "AEGISS_LLM_API_KEY": "saved"}}
	for _, change := range []Values{
		{"AEGISS_LLM_BASE_URL": "https://changed.example/v1"},
		{"AEGISS_LLM_PROXY": "http://changed.example"},
		{"AEGISS_LLM_PROVIDER": "gemini"},
		{"AEGISS_LLM_INPUT_MICROS": "3"},
		{"AEGISS_LLM_CALL_TIMEOUT": "1801s"},
		{"AEGISS_MCP_READ_TOKEN": "short"},
		{"AEGISS_WEBHOOK_TOKEN": "0123456789abcdef0123456789abcdef"},
		{"AEGISS_MCP_READ_TOKEN": "0123456789abcdef0123456789abcdef", "AEGISS_MCP_WRITE_TOKEN": "0123456789abcdef0123456789abcdef"},
	} {
		if _, err := d.Patch(nil, change); err == nil {
			t.Error("invalid change accepted")
		}
	}
	root := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "outside")); err != nil {
		t.Skip(err)
	}
	next, err := d.Patch(nil, Values{"AEGISS_LLM_API_KEY": "new", "AEGISS_LLM_BASE_URL": "https://changed.example/v1", "AEGISS_EMBEDDING_CA_FILE": filepath.Join(root, "outside")})
	if err != nil {
		t.Fatal(err)
	}
	values, _ := next.Resolve(Values{"AEGISS_SETTINGS_ROOT": root})
	if !errors.Is(next.CheckPaths(values), ErrPath) {
		t.Fatal("symlink escaped settings root")
	}
	if d.Values["AEGISS_LLM_API_KEY"] != "saved" {
		t.Fatal("changed original settings")
	}
}

func TestEncryptedSettingsRestart(t *testing.T) {
	file := File{Dir: t.TempDir(), Instance: "one"}
	d, err := file.Load()
	if err != nil || d.Revision != 0 {
		t.Fatal("first start", err)
	}
	d.Values["AEGISS_CHANNEL_SECRET"] = "retired"
	d.Values["AEGISS_LLM_API_KEY"] = "test-web-secret"
	d.Revision++
	if err := file.Save(d); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".settings-key", ".settings.enc"} {
		path := filepath.Join(file.Dir, name)
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("settings permissions", err)
		}
		raw, err := os.ReadFile(path)
		if err != nil || bytes.Contains(raw, []byte("test-web-secret")) {
			t.Fatal("cleartext secret", err)
		}
	}
	loaded, err := file.Load()
	if err != nil || loaded.Revision != 1 || loaded.Values["AEGISS_LLM_API_KEY"] != "test-web-secret" {
		t.Fatal("restart", err)
	}
	if _, ok := loaded.Values["AEGISS_CHANNEL_SECRET"]; ok {
		t.Fatal("retired notification secret loaded")
	}
	if _, err := loaded.Patch(nil, Values{"AEGISS_CHANNEL_SECRET": "new"}); err != ErrInvalid {
		t.Fatal("retired notification setting editable", err)
	}
	file.Instance = "other"
	if _, err := file.Load(); err == nil {
		t.Fatal("another instance decrypted settings")
	}
	file.Instance = "one"
	if err := os.Remove(filepath.Join(file.Dir, ".settings-key")); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Load(); err == nil {
		t.Fatal("ignored missing key")
	}
}

func TestModelURLTrailingSlashRetainsKey(t *testing.T) {
	for _, field := range catalog {
		t.Setenv(field.Key, "")
	}
	d := Document{Values: Values{"AEGISS_LLM_ALTERNATE_API_KEY": "saved", "AEGISS_LLM_ALTERNATE_BASE_URL": "https://example.org/v1/"}}
	for _, url := range []string{"https://example.org/v1", "https://example.org/v1///"} {
		next, err := d.Patch(nil, Values{"AEGISS_LLM_ALTERNATE_BASE_URL": url})
		if err != nil || next.Values["AEGISS_LLM_ALTERNATE_API_KEY"] != "saved" {
			t.Fatalf("slash-only change lost key: %v", err)
		}
	}
	for _, url := range []string{"https://example.org/v2/", "https://other.example/v1/", "https://example.org/v1%2F", ""} {
		if _, err := d.Patch(nil, Values{"AEGISS_LLM_ALTERNATE_BASE_URL": url}); !errors.Is(err, ErrDestination) {
			t.Fatalf("accepted changed destination %q: %v", url, err)
		}
	}
}

func TestWebSearchSettingsValidationAndKeyProtection(t *testing.T) {
	for _, field := range catalog {
		t.Setenv(field.Key, "")
	}
	d := Document{Values: Values{
		"AEGISS_WEBSEARCH_PROVIDER":       "tavily",
		"AEGISS_WEBSEARCH_TAVILY_API_KEY": "tvly-secret",
		"AEGISS_WEBSEARCH_BRAVE_API_KEY":  "brave-secret",
	}}
	if _, err := d.Patch(nil, Values{"AEGISS_WEBSEARCH_PROVIDER": "unknown"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unknown websearch provider, got %v", err)
	}
	// Switching active provider preserves every provider's independently saved API key.
	switched, err := d.Patch(nil, Values{"AEGISS_WEBSEARCH_PROVIDER": "brave"})
	if err != nil || switched.Values["AEGISS_WEBSEARCH_TAVILY_API_KEY"] != "tvly-secret" || switched.Values["AEGISS_WEBSEARCH_BRAVE_API_KEY"] != "brave-secret" {
		t.Fatalf("switching websearch provider failed or dropped keys: %v", err)
	}
	// Changing global websearch proxy does not require re-entering saved provider API keys.
	proxied, err := d.Patch(nil, Values{"AEGISS_WEBSEARCH_PROXY": "http://host.docker.internal:6152"})
	if err != nil || proxied.Values["AEGISS_WEBSEARCH_PROXY"] != "http://host.docker.internal:6152" ||
		proxied.Values["AEGISS_WEBSEARCH_TAVILY_API_KEY"] != "tvly-secret" ||
		proxied.Values["AEGISS_WEBSEARCH_BRAVE_API_KEY"] != "brave-secret" {
		t.Fatalf("changing websearch proxy failed or dropped keys: %v", err)
	}
	// Changing a provider's BASE_URL without re-entering its own API key is blocked.
	if _, err := d.Patch(nil, Values{"AEGISS_WEBSEARCH_TAVILY_BASE_URL": "https://custom.tavily.example"}); !errors.Is(err, ErrWebSearchDestination) {
		t.Fatalf("expected ErrWebSearchDestination when changing tavily base_url with retained key, got %v", err)
	}
	next, err := d.Patch(nil, Values{
		"AEGISS_WEBSEARCH_TAVILY_BASE_URL": "https://custom.tavily.example",
		"AEGISS_WEBSEARCH_TAVILY_API_KEY":  "tvly-new-secret",
	})
	if err != nil || next.Values["AEGISS_WEBSEARCH_TAVILY_API_KEY"] != "tvly-new-secret" {
		t.Fatalf("valid websearch update failed: %v", err)
	}
}

func TestWebSearchProxyVisibility(t *testing.T) {
	for _, field := range catalog {
		t.Setenv(field.Key, "")
	}
	plain := Document{Values: Values{"AEGISS_WEBSEARCH_PROXY": "http://127.0.0.1:7890"}}
	_, snap := plain.Resolve(nil)
	var found bool
	for _, f := range snap.Fields {
		if f.Key == "AEGISS_WEBSEARCH_PROXY" {
			found = true
			if f.Kind != "proxy" || f.Value != "http://127.0.0.1:7890" {
				t.Fatalf("plain proxy field = %+v, want kind=proxy value=http://127.0.0.1:7890", f)
			}
		}
	}
	if !found {
		t.Fatal("AEGISS_WEBSEARCH_PROXY missing from snapshot")
	}
	raw, _ := json.Marshal(snap)
	if !bytes.Contains(raw, []byte("http://127.0.0.1:7890")) {
		t.Fatal("expected plain proxy URL in snapshot JSON")
	}

	withCreds := Document{Values: Values{"AEGISS_WEBSEARCH_PROXY": "http://user:pass@127.0.0.1:7890"}}
	_, credSnap := withCreds.Resolve(nil)
	for _, f := range credSnap.Fields {
		if f.Key == "AEGISS_WEBSEARCH_PROXY" {
			if f.Kind != "secret" || f.Value != "" {
				t.Fatalf("credentialed proxy field = %+v, want kind=secret value=\"\"", f)
			}
		}
	}
	credRaw, _ := json.Marshal(credSnap)
	if bytes.Contains(credRaw, []byte("user:pass")) {
		t.Fatal("proxy credentials leaked into snapshot")
	}
}
