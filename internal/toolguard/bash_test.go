package toolguard

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/sandbox"
)

func TestBashForeground(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell syntax")
	}
	tc := &actool.ToolContext{WorkingDir: t.TempDir(), Env: []string{"AEGISS_TEST_MARKER=from-session"}}
	res, _ := NewBash().Call(context.Background(), []byte(`{"command":"printf '%s %s' \"$AEGISS_TEST_MARKER\" \"$PWD\""}`), tc)
	cwd, err := filepath.EvalSymlinks(tc.WorkingDir)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || res.Flatten() != "from-session "+cwd {
		t.Fatalf("cwd/env not passed: %s", res.Flatten())
	}
	res, _ = NewBash().Call(context.Background(), []byte(`{"command":"sleep 10", "timeout_ms":100}`), tc)
	if !res.IsError || !strings.Contains(res.Flatten(), "timed out") {
		t.Fatalf("missing timeout: %s", res.Flatten())
	}
	cappedCtx := WithTimeoutCap(context.Background(), 120*time.Millisecond, "Planner Bash is capped; delegate to a Worker via create_intent.")
	res, _ = NewBash().Call(cappedCtx, []byte(`{"command":"sleep 10", "timeout_ms":5000}`), tc)
	if !res.IsError || !strings.Contains(res.Flatten(), "configured limit 120ms") || !strings.Contains(res.Flatten(), "create_intent") {
		t.Fatalf("missing timeout cap enforcement or hint: %s", res.Flatten())
	}
}

func TestBashBackground(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell syntax")
	}
	t.Setenv("AGENT_CORE_DISABLE_BACKGROUND_TASKS", "")
	t.Setenv(EnvToolMemoryLimitMB, "0")
	t.Setenv(EnvToolPidsLimit, "0")
	mgr, err := actool.NewManager("aegiss-toolguard-" + filepath.Base(filepath.Dir(t.TempDir())))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Cleanup)
	tc := &actool.ToolContext{Tasks: mgr, WorkingDir: t.TempDir(), Env: []string{"AEGISS_TEST_MARKER=background-session"}}
	invoke := func(command string, timeoutMS int) string {
		t.Helper()
		in, _ := json.Marshal(map[string]any{"command": command, "run_in_background": true, "timeout_ms": timeoutMS})
		res, err := NewBash().Call(context.Background(), in, tc)
		if err != nil || res.IsError {
			t.Fatalf("start background command: %s %v", res.Flatten(), err)
		}
		tasks := mgr.List()
		return tasks[len(tasks)-1].ID
	}
	id := invoke(`printf '%s\n' "$AEGISS_TEST_MARKER"; sleep 10`, 500)
	info, done := mgr.Wait(context.Background(), id, 5*time.Second)
	out, err := mgr.Output(id, 1024)
	if !done || info.Status != actool.TaskFailed || err != nil || !strings.Contains(out, "background-session") || !strings.Contains(out, "timed out") {
		t.Fatalf("background timeout not surfaced: %+v, output %q, error %v", info, out, err)
	}

	id = invoke(`touch ready; sleep 2; touch survived`, 5000)
	waitUntil := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(tc.WorkingDir, "ready")); err == nil {
			break
		}
		if time.Now().After(waitUntil) {
			t.Fatal("background command did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	mgr.Kill(id)
	if info, done := mgr.Wait(context.Background(), id, 5*time.Second); !done || info.Status != actool.TaskKilled {
		t.Fatalf("TaskStop did not stop helper: %+v", info)
	}
	// A stopped shell would otherwise write this file after its sleep.
	time.Sleep(2200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(tc.WorkingDir, "survived")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("TaskStop left the inner shell running: stat = %v", err)
	}
}

func TestBashBackgroundMemory(t *testing.T) {
	if !watchdogAvailable() {
		t.Skip("requires a process memory watchdog")
	}
	t.Setenv("AGENT_CORE_DISABLE_BACKGROUND_TASKS", "")
	t.Setenv(EnvToolMemoryLimitMB, "16")
	t.Setenv(EnvToolPidsLimit, "0")
	mgr, err := actool.NewManager("aegiss-toolguard-memory-" + filepath.Base(filepath.Dir(t.TempDir())))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Cleanup)
	tc := &actool.ToolContext{Tasks: mgr, WorkingDir: t.TempDir(), Env: []string{"AEGISS_TEST_GUARD_CHILD=memory", "AEGISS_TEST_EXECUTABLE=" + os.Args[0]}}
	res, err := NewBash().Call(context.Background(), []byte(`{"command":"\"$AEGISS_TEST_EXECUTABLE\" -test.run='^TestGuardChild$'", "run_in_background":true, "timeout_ms":5000}`), tc)
	if err != nil || res.IsError {
		t.Fatalf("start background command: %s %v", res.Flatten(), err)
	}
	info, done := mgr.Wait(context.Background(), mgr.List()[0].ID, 7*time.Second)
	out, err := mgr.Output(info.ID, 1024)
	if !done || info.Status != actool.TaskFailed || err != nil || !strings.Contains(out, "memory limit exceeded") {
		t.Fatalf("background memory limit not surfaced: %+v, output %q, error %v", info, out, err)
	}
}

func TestBashReceivesGlobalProxyEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell syntax")
	}
	t.Cleanup(egressproxy.ResetGlobal)
	egressproxy.SetGlobal(egressproxy.Config{
		ProxyURL: "http://127.0.0.1:7890",
		NoProxy:  "searxng,.local",
	})
	tc := &actool.ToolContext{WorkingDir: t.TempDir()}
	res, err := NewBash().Call(context.Background(), []byte(`{"command":"printf '%s|%s|%s' \"$HTTP_PROXY\" \"$HTTPS_PROXY\" \"$NO_PROXY\""}`), tc)
	if err != nil || res.IsError {
		t.Fatalf("bash call failed: %v %s", err, res.Flatten())
	}
	want := "http://127.0.0.1:7890|http://127.0.0.1:7890|localhost,127.0.0.1,::1,searxng,.local"
	if res.Flatten() != want {
		t.Fatalf("proxy env = %q, want %q", res.Flatten(), want)
	}
}

func TestBashReturnsSandboxInitErrorInsteadOfFallback(t *testing.T) {
	prev := sandbox.Default()
	t.Cleanup(func() { sandbox.SetDefault(prev) })

	sandbox.SetDefault(sandbox.NewFailed(sandbox.Config{Mode: sandbox.ModeDocker}, errors.New("bad docker host")))
	dir := t.TempDir()
	tc := &actool.ToolContext{WorkingDir: dir}
	res, err := NewBash().Call(WithWorkspace(context.Background(), dir), []byte(`{"command":"echo hi"}`), tc)
	if err != nil {
		t.Fatalf("unexpected tool error: %v", err)
	}
	msg := res.Flatten()
	if !res.IsError || !strings.Contains(msg, "Docker sandbox initialization failed") || !strings.Contains(msg, "bad docker host") {
		t.Fatalf("expected sandbox init error, got: %q (isError=%v)", msg, res.IsError)
	}
	if strings.Contains(msg, "bubblewrap") {
		t.Fatalf("must not fall back to bubblewrap error when Docker sandbox failed init: %q", msg)
	}
}

func TestMissingBubblewrapErrorIncludesContainerHint(t *testing.T) {
	orig := runningInContainer
	t.Cleanup(func() { runningInContainer = orig })

	runningInContainer = func() bool { return false }
	if got := missingBubblewrapError().Error(); got != "local commands require bubblewrap or the Docker sandbox" {
		t.Fatalf("host error = %q", got)
	}

	runningInContainer = func() bool { return true }
	got := missingBubblewrapError().Error()
	if !strings.Contains(got, "AEGISS_SANDBOX_MODE=docker") || !strings.Contains(got, "AEGISS_HOST_DATA_DIR") {
		t.Fatalf("container error missing docker sandbox hint: %q", got)
	}
}

func TestRewriteSandboxPaths(t *testing.T) {
	root := t.TempDir()
	out := rewriteSandboxPaths("saved to "+filepath.Join(root, ".tool-out", "spill.txt"), root)
	want := "saved to " + filepath.ToSlash(filepath.Join("/workspace", ".tool-out", "spill.txt"))
	if filepath.ToSlash(out) != want {
		t.Fatalf("rewritten = %q, want %q", out, want)
	}
	if got := rewriteSandboxPaths("keep /etc/hosts", "/"); got != "keep /etc/hosts" {
		t.Fatalf("root=/ should be no-op, got %q", got)
	}
}

func TestCaptureSpillPathRewrittenInSandbox(t *testing.T) {
	localRoot := t.TempDir()
	outDir := filepath.Join(localRoot, ".tool-out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tc := &actool.ToolContext{
		MaxOutputChars: 64,
		OutputDir:      outDir,
	}
	captured := actool.Capture(tc, strings.Repeat("A", 200))
	rewritten := rewriteSandboxPaths(captured, localRoot)
	if strings.Contains(rewritten, localRoot) {
		t.Fatalf("rewritten output still exposes host path %q: %q", localRoot, rewritten)
	}
	if !strings.Contains(rewritten, "/workspace/.tool-out/") {
		t.Fatalf("expected /workspace/.tool-out/ in rewritten output, got %q", rewritten)
	}
}
