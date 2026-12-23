package toolguard

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

// NewBash keeps the SDK permission floor but runs commands through Aegiss's guard.
func NewBash() actool.CoreTool {
	base := actool.NewBash()
	schema := maps.Clone(base.InputSchema())
	props := maps.Clone(schema["properties"].(map[string]any))
	if _, ok := props["run_in_background"]; ok {
		props["run_in_background"] = map[string]any{"type": "boolean", "description": "Run asynchronously; read output with TaskOutput and stop it with TaskStop. The same memory and time limits apply."}
	}
	props["timeout_ms"] = map[string]any{"type": "integer", "description": "Command timeout in milliseconds (operator-configured default, normally 120000)."}
	schema["properties"] = props
	return actool.Build(actool.Spec{
		Name:        base.Name(),
		Description: base.Description(),
		Prompt:      strings.Replace(base.Prompt(), "A timeout (default 120s, max 600s) applies.", "Commands are terminated at their timeout instead of moving to the background.", 1),
		Schema:      schema,
		ReadOnly:    base.IsReadOnly,
		Concurrent:  base.IsConcurrencySafe,
		Permissions: base.CheckPermissions,
		Run:         runGuardedBash,
	})
}

func runGuardedBash(ctx context.Context, input json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	var in struct {
		Command         string `json:"command"`
		TimeoutMS       int    `json:"timeout_ms"`
		RunInBackground bool   `json:"run_in_background"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return actool.Result{}, err
	}
	if strings.TrimSpace(in.Command) == "" {
		return actool.Errorf("Error: command is required"), nil
	}

	// Custom command tools can invoke this handler directly, outside norma's
	// permission pipeline. Always enforce the same catastrophic-command floor.
	if dec := actool.NewBash().CheckPermissions(ctx, input, permission.Context{}); dec.Behavior == permission.Deny {
		return actool.Errorf(dec.Message), nil
	}
	cfg := FromEnv()
	timeout := cfg.ResolveTimeout(in.TimeoutMS)
	var capNote string
	if capLimit, note, ok := TimeoutCapFrom(ctx); ok && timeout > capLimit {
		timeout = capLimit
		capNote = note
	}
	if mgr := sandbox.Default(); mgr != nil {
		if err := mgr.InitErr(); err != nil {
			return actool.Errorf(fmt.Sprintf("Docker sandbox initialization failed: %v", err)), nil
		}
		if mgr.Enabled() {
			return runGuardedBashSandbox(ctx, mgr, tc, cfg, in.Command, timeout, capNote, in.RunInBackground)
		}
	}
	if !hasWorkspace(ctx) && in.RunInBackground && tc != nil && tc.Tasks != nil && !actool.BackgroundTasksDisabled() {
		return runGuardedBashBackground(tc, cfg, in.Command, timeout)
	}

	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	shell, flags := platformShellCmd()
	cmd := exec.Command(shell, append(flags, in.Command)...)
	proxyEnv := egressproxy.EnvVars("", "", false)
	var extra []string
	if tc != nil {
		cmd.Dir = tc.WorkingDir
		extra = MergeEnv(proxyEnv, EnsureTempEnv(tc.WorkingDir, tc.Env))
		if env := mergedEnv(extra); env != nil {
			cmd.Env = env
		}
	} else if len(proxyEnv) > 0 {
		extra = proxyEnv
		cmd.Env = mergedEnv(extra)
	}

	if hasWorkspace(ctx) {
		if tc == nil {
			return actool.Errorf("Workspace missing"), nil
		}
		if err := ConfineLocal(ctx, cmd, extra); err != nil {
			return actool.Errorf(err.Error()), nil
		}
	}
	res := Run(cctx, cfg, cmd)
	toolreceipt.Command(ctx, in.Command, res.ExitCode, res.Output)
	out := actool.Capture(tc, res.Output)
	if res.OutputTruncated {
		out += outputLimitNote
	}
	if res.MemoryKilled {
		if strings.TrimSpace(out) == "" {
			out = "(no output)"
		}
		return actool.Errorf(out + "\n\n" + FormatMemoryKilled(res.PeakMemoryBytes, res.MemoryLimitBytes, res.KilledByCgroup)), nil
	}
	if res.TimedOut {
		return actool.Errorf(out + timeoutNoteWithHint(timeout, capNote)), nil
	}
	if ctx.Err() != nil {
		return actool.Errorf("Error: " + ctx.Err().Error()), nil
	}
	if res.Err != nil {
		if res.ExitCode >= 0 {
			if strings.TrimSpace(out) == "" {
				out = "(no output)"
			}
			return actool.Errorf(fmt.Sprintf("%s\n\n[exit code %d]", out, res.ExitCode)), nil
		}
		return actool.Errorf(fmt.Sprintf("%s\n\n[failed to run: %v]", out, res.Err)), nil
	}
	if strings.TrimSpace(out) == "" {
		out = "(command produced no output)"
	}
	return actool.Text(out), nil
}

func platformShellCmd() (string, []string) {
	if runtime.GOOS == "windows" {
		return "powershell", []string{"-NoProfile", "-NonInteractive", "-Command"}
	}
	return "bash", []string{"-c"}
}

func mergedEnv(extra []string) []string {
	if len(extra) == 0 {
		return nil
	}
	return MergeEnv(os.Environ(), extra)
}

func timeoutNote(limit time.Duration) string {
	return fmt.Sprintf("\n\n[command timed out (configured limit %s)]", limit)
}

func timeoutNoteWithHint(limit time.Duration, hint string) string {
	note := timeoutNote(limit)
	if strings.TrimSpace(hint) != "" {
		note += "\n" + strings.TrimSpace(hint)
	}
	return note
}

func runGuardedBashSandbox(ctx context.Context, mgr *sandbox.Manager, tc *actool.ToolContext, cfg Config, command string, timeout time.Duration, capNote string, background bool) (actool.Result, error) {
	target, ok := sandbox.TargetFrom(ctx)
	ephemeral := false
	if !ok {
		target = sandbox.Target{Scope: sandbox.ScopeEphemeral, OwnerID: fmt.Sprintf("bash-%d", time.Now().UnixNano())}
		ephemeral = true
		defer func() {
			rctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = mgr.Remove(rctx, target)
		}()
	}
	localRoot := mgr.Config().LocalRootFor(target)
	containerWorkDir := sandbox.ContainerWorkDir
	if tc != nil && tc.WorkingDir != "" {
		containerWorkDir = sandbox.HostToContainerPath(localRoot, tc.WorkingDir)
	}
	if background && !ephemeral && tc != nil && tc.Tasks != nil && !actool.BackgroundTasksDisabled() {
		return runGuardedBashBackgroundSandbox(tc, mgr, target, containerWorkDir, cfg, command, timeout)
	}
	var extraEnv []string
	if tc != nil && len(tc.Env) > 0 {
		extraEnv = append(extraEnv, tc.Env...)
	}
	res := mgr.Exec(ctx, target, sandbox.ExecSpec{
		Cmd:         []string{"bash", "-c", command},
		WorkDir:     containerWorkDir,
		Env:         extraEnv,
		Timeout:     timeout,
		MaxOutput:   cfg.MaxOutputBytes,
		KillOnAbort: true,
	})
	toolreceipt.Command(ctx, command, res.ExitCode, res.Output)
	out := rewriteSandboxPaths(actool.Capture(tc, res.Output), localRoot)
	if res.OutputTruncated {
		out += outputLimitNote
	}
	if res.TimedOut {
		return actool.Errorf(out + timeoutNoteWithHint(timeout, capNote)), nil
	}
	if ctx.Err() != nil {
		return actool.Errorf("Error: " + ctx.Err().Error()), nil
	}
	if res.Err != nil {
		if res.ExitCode >= 0 {
			if strings.TrimSpace(out) == "" {
				out = "(no output)"
			}
			return actool.Errorf(fmt.Sprintf("%s\n\n[exit code %d]", out, res.ExitCode)), nil
		}
		return actool.Errorf(fmt.Sprintf("%s\n\n[failed to run in sandbox: %v]", out, res.Err)), nil
	}
	if strings.TrimSpace(out) == "" {
		out = "(command produced no output)"
	}
	return actool.Text(out), nil
}

func rewriteSandboxPaths(text, localRoot string) string {
	clean := filepath.Clean(strings.TrimSpace(localRoot))
	if text == "" || clean == "" || clean == "." || clean == "/" {
		return text
	}
	rootReal, err := filepath.EvalSymlinks(clean)
	if err != nil {
		rootReal = clean
	}
	text = strings.ReplaceAll(text, rootReal, sandbox.ContainerWorkDir)
	if clean != rootReal {
		text = strings.ReplaceAll(text, clean, sandbox.ContainerWorkDir)
	}
	return text
}
