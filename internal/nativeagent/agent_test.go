//go:build unix

package nativeagent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, id, script string) Agent {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fixture cli")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nset -eu\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AEGISS_NATIVE_"+map[string]string{Claude: "CLAUDE", Codex: "CODEX", Grok: "GROK"}[id]+"_BIN", bin)
	return Config(id)
}

func TestNativeCLI(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "secret")
	t.Setenv("OPENAI_API_KEY", "secret")
	t.Setenv("XAI_API_KEY", "secret")
	t.Setenv("AEGISS_INTEGRATION_DSN", "secret")
	for _, id := range []string{Claude, Codex, Grok} {
		t.Run(id, func(t *testing.T) {
			script := `
if env | grep -Eq 'API_KEY|AEGISS_|ANTHROPIC_|OPENAI_|XAI_|CLAUDECODE'; then exit 7; fi
case "$1" in
 auth) test "$*" = "auth status --json"; echo '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"private"}'; exit;;
 login) test "$*" = "login status"; echo "Logged in using ChatGPT" >&2; exit;;
esac
test -f input.txt && test "$(cat input.txt)" = "material"
test ! -e .git
grep -q 'make a draft' || exit 11
case "$1" in
 exec)
 echo "$*" | grep -q -- '--sandbox workspace-write'
 echo "$*" | grep -q -- '--ignore-user-config'
 printf 'draft' > deliverable.md
 echo '{"type":"item.completed","item":{"type":"agent_message","text":"done"}}'
 echo '{"type":"turn.completed","usage":{"input_tokens":20,"cached_input_tokens":5,"output_tokens":4}}'
 exit;;
 -p)
 echo "$*" | grep -q -- '--restricted'
 echo "$*" | grep -q -- '--tools Read,Write,Edit'
 printf 'draft' > deliverable.md;;
 --sandbox)
 echo "$*" | grep -q -- '--tools read_file'
 echo '{"type":"system","subtype":"init"}';;
 *) exit 14;;
esac
echo '{"type":"result","subtype":"success","result":"draft","modelUsage":{"sample":{}},"usage":{"input_tokens":20,"output_tokens":4},"num_turns":2,"total_cost_usd":0.01}'`
			agent := fixture(t, id, script)
			inspected := agent.Inspect(t.Context())
			encoded, _ := json.Marshal(inspected)
			if (id != Grok && inspected.Status != "ready") || (id == Grok && inspected.Status != "unchecked") || strings.Contains(string(encoded), "private") || strings.Contains(string(encoded), agent.bin) {
				t.Fatal(string(encoded))
			}
			if err := agent.Check(t.Context()); err != nil {
				t.Fatal(err)
			}
			text, u, err := agent.Run(t.Context(), "make a draft", "material", true)
			if err != nil || text != "draft" || u.Input == nil || *u.Input != 20 || u.Output == nil || *u.Output != 4 {
				t.Fatal(text, u, err)
			}
			if id == Codex && (u.EstimatedUSD != nil || u.Cached == nil || *u.Cached != 5) || id != Codex && (u.Model != "sample" || u.EstimatedUSD == nil || *u.EstimatedUSD != 0.01) {
				t.Fatal(u)
			}
		})
	}
}

func TestNativeFailures(t *testing.T) {
	t.Setenv("AEGISS_NATIVE_CLAUDE_BIN", "claude")
	if Config(Claude).Available() {
		t.Fatal("relative path enabled")
	}
	t.Setenv("AEGISS_NATIVE_CLAUDE_MODEL", "--override")
	if fixture(t, Claude, "exit 0").Available() {
		t.Fatal("invalid model")
	}
	t.Setenv("AEGISS_NATIVE_CLAUDE_MODEL", "")
	agent := fixture(t, Claude, `echo '{"loggedIn":false}'; exit 1`)
	if agent.Check(t.Context()) != ErrLogin || agent.Inspect(t.Context()).Status != "login_required" {
		t.Fatal("login")
	}
	agent = fixture(t, Codex, `echo 'Logged in using API key' >&2`)
	if agent.Check(t.Context()) != ErrProbe {
		t.Fatal("key login accepted")
	}
	for _, test := range []struct {
		script string
		want   error
	}{
		{`echo "not logged in" >&2; exit 1`, ErrLogin},
		{`echo 'private' >&2; exit 2`, ErrFailed},
		{`echo '{"type":"result","subtype":"success","result":"fake","permission_denials":[{}]}'`, ErrPermission},
		{`echo '{"type":"result","subtype":"success","result":"bad","usage":{"input_tokens":-1}}'`, ErrOutput},
		{`echo hidden > sibling; ln sibling deliverable.md; echo '{"type":"result","subtype":"success","result":"duplicate"}'`, ErrOutput},
		{`ln -s /etc/hosts deliverable.md; echo '{"type":"result","subtype":"success","result":"link"}'`, ErrOutput},
		{`head -c 2400000 /dev/zero`, ErrOutput},
	} {
		_, _, err := fixture(t, Claude, test.script).Run(t.Context(), "x", "", true)
		if !errors.Is(err, test.want) {
			t.Fatal(test.script, err)
		}
	}
	for _, data := range []string{`{"type":"turn.completed"}`, `{"type":"item.completed","item":{"type":"agent_message","text":"done"}}`, `{"type":"item.started","item":{"type":"command_execution"}}`, `{"type":"turn.failed"}`} {
		if _, err := parse(Codex, []byte(data), &Stats{}); err == nil {
			t.Fatal(data)
		}
	}
	slow := fixture(t, Codex, "sleep 20 & wait")
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, _, err := slow.Run(ctx, "x", "", false); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatal("cancellation", err)
	}
}

// Explicitly opt in to inspecting a local installation. Never run a model.
func TestNativeLoginStatus(t *testing.T) {
	if os.Getenv("AEGISS_TEST_NATIVE_STATUS") != "1" {
		t.Skip("login status only")
	}
	for _, id := range []string{Claude, Codex, Grok} {
		t.Log(id, Config(id).Inspect(t.Context()).Status)
	}
}
