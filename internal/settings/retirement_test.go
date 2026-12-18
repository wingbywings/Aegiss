package settings

import (
	"errors"
	"strings"
	"testing"
)

func TestRetiredConnectorsAndScopedPlaywright(t *testing.T) {
	f := File{Dir: t.TempDir(), Instance: "upgrade"}
	retired := []string{"AEGISS_DIAGNOSTICS_TOKEN", "AEGISS_DIRECTORY_PROJECT", "AEGISS_DIRECTORY_ROOT",
		"AEGISS_APP_VERIFIER_IMAGE_ID", "AEGISS_SOURCE_VERIFIER_IMAGE_ID", "AEGISS_EVOLUTION_VERIFIER_IMAGE_ID", "AEGISS_EXPERIMENT_VERIFIER_IMAGE_ID",
		"AEGISS_GIT_WORKSPACES", "AEGISS_GIT_DIRECT", "AEGISS_FILE_RUNNER", "AEGISS_FILE_WORKER_IMAGE", "AEGISS_LOCAL_FILE_WORKER",
		"AEGISS_MANAGED_RUNNER_PROJECT", "AEGISS_SSH_DIRECTORY", "AEGISS_HTTP_RESOURCE_URL", "AEGISS_MYSQL_RESOURCE_DSN",
		"AEGISS_POSTGRES_RESOURCE_DSN", "AEGISS_SQLITE_RESOURCE_QUERY_FILE", "AEGISS_DEVICE_RESOURCE_URL",
		"AEGISS_PLUGIN_RESOURCE_IMAGE_ID", "AEGISS_SCRIPT_RESOURCE_IMAGE_ID", "AEGISS_BROWSER_LIVE_DOWNLOADS"}
	d := Document{Revision: 1, Values: Values{
		"AEGISS_BROWSER_RESOURCE_PROJECT": "7", "AEGISS_BROWSER_RESOURCE_IMAGE_ID": "pinned",
		"AEGISS_BROWSER_LIVE_URL": "https://example.invalid/", "AEGISS_BROWSER_LIVE_PATHS": "/assets",
		"AEGISS_WEBHOOK_PROJECT": "8", "AEGISS_MCP_PROJECT": "10",
	}}
	for old, key := range playwrightKeys {
		t.Setenv(old, "")
		t.Setenv(key, "")
	}
	for _, k := range retired {
		d.Values[k] = "retired"
		t.Setenv(k, "ignored")
	}
	if err := f.Save(d); err != nil {
		t.Fatal(err)
	}
	loaded, err := f.Load()
	if err != nil {
		t.Fatal(err)
	}
	v, s := loaded.Resolve(nil)
	for _, k := range retired {
		if loaded.Values[k] != "" || v[k] != "" {
			t.Fatalf("retained %s", k)
		}
		if _, err := loaded.Patch(nil, Values{k: "1"}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted retired setting %s", k)
		}
	}
	for _, field := range s.Fields {
		if strings.HasPrefix(field.Key, "AEGISS_GIT_") || strings.HasSuffix(field.Group, "_RESOURCE") || field.Group == "RUNNER" || field.Group == "SSH" {
			t.Fatal(field.Key)
		}
	}
	if v["AEGISS_WEBHOOK_PROJECT"] != "8" || v["AEGISS_MCP_PROJECT"] != "" {
		t.Fatal("only Webhook should retain a domain binding")
	}
	for old, key := range playwrightKeys {
		if v[key] != d.Values[old] || loaded.Values[old] != "" {
			t.Fatal(key)
		}
	}
	t.Setenv("AEGISS_BROWSER_RESOURCE_PROJECT", "11")
	if v, _ := loaded.Resolve(nil); v["AEGISS_PLAYWRIGHT_PROJECT"] != "11" {
		t.Fatal("host scope lost")
	}
	t.Setenv("AEGISS_PLAYWRIGHT_PROJECT", "12")
	if v, _ := loaded.Resolve(nil); v["AEGISS_PLAYWRIGHT_PROJECT"] != "12" {
		t.Fatal("new host scope ignored")
	}
}

func TestGlobalMCPSettings(t *testing.T) {
	const read, write = "AEGISS_MCP_READ_TOKEN", "AEGISS_MCP_WRITE_TOKEN"
	for _, key := range []string{legacyMCPProject, read, write} {
		t.Setenv(key, "")
	}
	global := strings.Repeat("g", 32)
	d := Document{Values: Values{legacyMCPProject: "10", read: strings.Repeat("r", 32), write: strings.Repeat("w", 32)}}
	v, snap := d.Resolve(nil)
	if snap.LegacyMCP != "web" || v[legacyMCPProject] != "" || v[read] != "" || v[write] != "" {
		t.Fatal("legacy configuration must not grant global access")
	}
	for _, field := range snap.Fields {
		if field.Group == "MCP" && (field.Kind != "secret" || field.Set || field.Locked) {
			t.Fatal(field.Key)
		}
	}
	if _, err := d.Patch(nil, Values{legacyMCPProject: "1"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted a service domain")
	}
	next, err := d.Patch(nil, Values{read: global})
	if err != nil {
		t.Fatal(err)
	}
	v, snap = next.Resolve(nil)
	if snap.LegacyMCP != "" || next.Values[legacyMCPProject] != "" || v[read] != global || v[write] != "" {
		t.Fatal("expected only the newly configured global token")
	}
	t.Setenv(write, strings.Repeat("w", 32))
	if _, err := d.Patch(nil, Values{read: global}); !errors.Is(err, ErrInvalid) {
		t.Fatal("changing the read token would promote a legacy environment write token")
	}
	t.Setenv(legacyMCPProject, "10")
	v, snap = next.Resolve(nil)
	if snap.LegacyMCP != "env" || v[read] != "" || v[write] != "" {
		t.Fatal("legacy environment must not grant global access")
	}
}
