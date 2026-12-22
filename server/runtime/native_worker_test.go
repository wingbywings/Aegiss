package runtimeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

const nativeDraftBody = `{"revision":1,"backend":"codex-native","mode":"draft","instruction":"Summarize","material":"chosen data","confirm_external":true}`
const nativePriceBody = `{"revision":1,"backend":"codex-native","mode":"price","currency":"USD","rows":` + smallPrices + `,"confirm_external":true}`

func fakeNativeCLI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "codex")
	m4Check(t, os.WriteFile(path, []byte(`#!/bin/sh
set -eu
if [ "$1" = login ];then
 if [ -e "$0.off" ];then echo "Not logged in" >&2;exit 1;fi
 echo "Logged in using ChatGPT" >&2;exit
fi
test "$1" = exec
echo run >> "$0.calls"
data=$(cat)
case "$data" in
 *"stall"*) touch "$0.waiting"; sleep 20;exit 1;;
 *PRIVATE*) exit 8;;
 *"chosen data"*) test "$(cat input.txt)" = "chosen data"
 echo '{"type":"item.completed","item":{"type":"agent_message","text":"Untrusted draft claims receipt #999"}}';;
 *"free"*) echo '{"type":"item.completed","item":{"type":"agent_message","text":"[{\"id\":\"free\",\"delta\":0}]"}}';;
 *) echo '{"type":"item.completed","item":{"type":"agent_message","text":"done with receipt #999"}}';;
esac
echo '{"type":"turn.completed","usage":{"input_tokens":19,"output_tokens":5}}'
`), 0700))
	t.Setenv("AEGISS_NATIVE_CODEX_BIN", path)
	t.Setenv("AEGISS_NATIVE_CLAUDE_BIN", "")
	t.Setenv("AEGISS_NATIVE_GROK_BIN", "")
	return path
}

func TestM4ExternalJobs(t *testing.T) {
	x := m4Fixture(t, false)
	bin := fakeNativeCLI(t)
	for _, body := range []string{nativeDraftBody, nativePriceBody, strings.Replace(nativePriceBody, "free", "forged", 1)} {
		e := x.task(t)
		g := x.store.ExplorationGraph(e.ID)
		answer := x.call(t, e, "native-jobs", body, "one", 202)
		if !bytes.Equal(answer, x.call(t, e, "native-jobs", body, "one", 202)) {
			t.Fatal("changed intent id")
		}
		n := x.execute(t, e)
		if n.Origin != db.NativeIntentOrigin {
			t.Fatal(n.Origin)
		}
		raw := x.call(t, e, "native-jobs", "", "read", 200)
		var d struct {
			Items []struct{ Result nativeResult }
		}
		m4Check(t, json.Unmarshal(raw, &d))
		if len(d.Items) != 1 || bytes.Contains(raw, []byte("chosen data")) || bytes.Contains(raw, []byte("#999")) {
			t.Fatal(string(raw))
		}
		result := d.Items[0].Result
		if !result.Launched || result.Attempt != n.AttemptID || result.Stats.Input == nil || *result.Stats.Input != 19 || result.Stats.EstimatedUSD != nil {
			t.Fatal(string(raw))
		}
		receipts, err := g.Receipts(x.ctx, 0)
		m4Check(t, err)
		if strings.Contains(body, "forged") {
			if n.State != "blocked" || len(receipts) != 0 || result.Verified || result.Fact != 0 {
				t.Fatal(string(raw))
			}
			continue
		}
		if n.State != "done" || len(receipts) != 1 || receipts[0].ID != result.Receipt || receipts[0].Attempt != n.AttemptID {
			t.Fatal(string(raw))
		}
		content, err := os.ReadFile(filepath.Join(x.dir, "explorations", itoa(e.ID), result.Delivery))
		m4Check(t, err)
		if toolreceipt.Hash(content) != receipts[0].Digest {
			t.Fatal("digest")
		}
		switch body {
		case nativeDraftBody:
			if result.Verified || result.Fact != 0 || !strings.HasSuffix(result.Delivery, ".txt") || !bytes.Contains(content, []byte("Untrusted draft")) {
				t.Fatal(string(raw))
			}
		case nativePriceBody:
			if !result.Verified || result.Fact == 0 || !bytes.Contains(content, []byte("| free | 0 | 0 | +0 |")) {
				t.Fatal(string(raw))
			}
		}
	}
	calls, err := os.ReadFile(bin + ".calls")
	m4Check(t, err)
	if string(calls) != "run\nrun\nrun\n" {
		t.Fatal(string(calls))
	}
}

func TestM4ExternalGuards(t *testing.T) {
	x := m4Setup(t)
	bin := fakeNativeCLI(t)
	e := x.task(t)
	x.call(t, e, "native-jobs", nativeDraftBody, "anonymous", 401)
	x.call(t, e, "native-jobs", nativeDraftBody, "", 422)
	x.call(t, e, "native-jobs", strings.Replace(nativeDraftBody, "true", "false", 1), "one", 422)
	x.call(t, e, "native-jobs", strings.Replace(nativeDraftBody, "codex-native", "claude-native", 1), "one", 409)
	x.call(t, e, "native-jobs", strings.Replace(nativeDraftBody, "chosen data", strings.Repeat("a", 32769), 1), "one", 422)
	x.call(t, e, "native-jobs", strings.Replace(nativeDraftBody, "{", `{"args":["--help"],`, 1), "one", 400)
	x.call(t, e, "native-jobs", nativeDraftBody, "one", 202)
	x.call(t, e, "native-jobs", nativePriceBody, "one", 409)
	m4Check(t, os.WriteFile(bin+".off", nil, 0600))
	raw := x.call(t, e, "native-jobs?status=1", "", "read", 200)
	if !bytes.Contains(raw, []byte("login_required")) || bytes.Contains(raw, []byte(bin)) {
		t.Fatal(string(raw))
	}
	x.call(t, e, "native-jobs", nativePriceBody, "two", 409)
	n := x.execute(t, e)
	if n.State != "blocked" || !strings.Contains(n.BlockedReason, "login") {
		t.Fatal(n.State, n.BlockedReason)
	}
	m4Check(t, os.Remove(bin+".off"))
	x.call(t, e, "native-jobs", nativePriceBody, "two", 202)
	_, err := x.store.SaveApprovalRule(x.ctx, &db.ApprovalRule{Name: "ask before external", ToolPattern: "Bash", ToolMatch: "glob", ArgPattern: "codex", MatchType: "string", Action: "ask", Enabled: true, Priority: 200})
	m4Check(t, err)
	x.live.coordinator.InvalidateCache()
	n = x.execute(t, e)
	if n.State != "blocked" || x.calls.Load() != 0 {
		t.Fatal(n.State)
	}
	if _, err = os.Stat(bin + ".calls"); !os.IsNotExist(err) {
		t.Fatal("external process started")
	}
	worker := x.live.workerExecutor(e, &db.ExplorationNode{Origin: "planner", Payload: n.Payload}, "work#1", resolvedLLM{}, nil, 1, 0)
	if _, ok := worker.(*nativeExecutor); ok {
		t.Fatal("planner selected native agent")
	}
}

func TestM4ExternalRecovery(t *testing.T) {
	x := m4Setup(t)
	bin := fakeNativeCLI(t)
	e := x.task(t)
	x.call(t, e, "native-jobs", nativeDraftBody, "one", 202)
	g := x.store.ExplorationGraph(e.ID)
	n, err := g.ClaimNextIntent(x.ctx, "work#1")
	m4Check(t, err)
	m4Check(t, g.CheckOperatorClaim(x.ctx, n, true))
	m4Check(t, g.SetIntentState(db.WithExecution(x.ctx, n.Revision, n.AttemptID), n.ID, []string{"running"}, "open", "recovery"))
	retry := x.execute(t, e)
	if retry.AttemptID == n.AttemptID || retry.State != "blocked" || x.calls.Load() != 0 {
		t.Fatal("unexpected recovery", retry)
	}
	if _, err = os.Stat(bin + ".calls"); !os.IsNotExist(err) {
		t.Fatal("replayed after recovery")
	}
}

// Exercise the real pool, including asynchronous cancellation and resume.
// No provider or real CLI is configured.
func TestM4ExternalPool(t *testing.T) {
	x := m4Fixture(t, false)
	bin := fakeNativeCLI(t)
	e := x.task(t)
	g := x.store.ExplorationGraph(e.ID)
	eng := x.live.engine.Load()
	eng.ProjectRedactor = func(ctx context.Context, id int64) (func(string) string, error) {
		return func(s string) string { return strings.ReplaceAll(s, "protected", "[redacted]") }, nil
	}
	post := func(material, key string, code int) int64 {
		raw := x.call(t, e, "native-jobs", strings.Replace(nativeDraftBody, "chosen data", material, 1), key, code)
		var a struct {
			ID int64 `json:"intent_id"`
		}
		m4Check(t, json.Unmarshal(raw, &a))
		return a.ID
	}
	post("protected", "sensitive", 409)
	x.live.Start(x.ctx, e)
	wait := func(id int64, state string) {
		t.Helper()
		for until := time.Now().Add(6 * time.Second); time.Now().Before(until); time.Sleep(30 * time.Millisecond) {
			n, err := g.GetNode(x.ctx, id)
			m4Check(t, err)
			if n != nil && n.State == state {
				return
			}
		}
		n, _ := g.GetNode(x.ctx, id)
		t.Fatalf("wanted %s, got %+v", state, n)
	}
	wait(post("chosen data", "approved", 202), "done")
	id := post("stall", "interrupt", 202)
	for until := time.Now().Add(6 * time.Second); ; time.Sleep(30 * time.Millisecond) {
		if _, err := os.Stat(bin + ".waiting"); err == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal("native CLI did not start")
		}
	}
	m4Check(t, x.live.Pause(e.ID))
	wait(id, "open")
	m4Check(t, x.live.Resume(e.ID))
	wait(id, "blocked")
	receipts, err := g.Receipts(x.ctx, 0)
	m4Check(t, err)
	calls, err := os.ReadFile(bin + ".calls")
	m4Check(t, err)
	if len(receipts) != 1 || string(calls) != "run\nrun\n" {
		t.Fatal("repeated charge or late delivery", receipts, string(calls))
	}
}
