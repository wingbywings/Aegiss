package polymarket

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/wallet"
)

const (
	containerRunnerScript = "/opt/aegiss-polymarket/pm-runner.mjs"
	defaultRunnerTimeout  = 60 * time.Second
	maxRunnerOutput       = 1 << 20 // 1 MiB
)

// RunnerRequest is passed to pm-runner.mjs over stdin (never argv).
type RunnerRequest struct {
	Mode        string         `json:"mode"`
	Action      string         `json:"action"`
	WalletAlias string         `json:"wallet_alias,omitempty"`
	Params      map[string]any `json:"params,omitempty"`
}

// RunnerResponse is returned by pm-runner.mjs on stdout.
type RunnerResponse struct {
	OK            bool            `json:"ok"`
	Action        string          `json:"action"`
	WalletAlias   string          `json:"wallet_alias,omitempty"`
	WalletAddress string          `json:"wallet_address,omitempty"`
	TxHash        string          `json:"tx_hash,omitempty"`
	OrderID       string          `json:"order_id,omitempty"`
	Data          json.RawMessage `json:"data,omitempty"`
	Error         string          `json:"error,omitempty"`
}

// RunnerFunc allows tests to replace the Node runner execution backend.
type RunnerFunc func(ctx context.Context, req RunnerRequest) (RunnerResponse, error)

// ExecuteRunner runs pm-runner.mjs in Docker sandbox mode (when enabled) or locally,
// redacts all outputs/errors, and records an audit event into wallet.AuditStore.
func ExecuteRunner(ctx context.Context, cfg ToolConfig, req RunnerRequest) (RunnerResponse, error) {
	started := time.Now()
	var resp RunnerResponse
	var runErr error

	if cfg.Runner != nil {
		resp, runErr = cfg.Runner(ctx, req)
	} else if cfg.Sandbox != nil && cfg.Sandbox.Enabled() {
		resp, runErr = execDockerRunner(ctx, cfg, req)
	} else {
		resp, runErr = execLocalRunner(ctx, cfg, req)
	}

	durationMS := time.Since(started).Milliseconds()
	resp.Error = wallet.RedactSecrets(resp.Error)
	if runErr != nil {
		runErr = errors.New(wallet.RedactSecrets(runErr.Error()))
	}

	status := "ok"
	errMsg := resp.Error
	if runErr != nil {
		status = "error"
		if errMsg == "" {
			errMsg = runErr.Error()
		}
	} else if !resp.OK {
		status = "error"
	}

	if cfg.DataDir != "" && cfg.ProjectID > 0 {
		alias := resp.WalletAlias
		if alias == "" {
			alias = req.WalletAlias
		}
		store := wallet.NewAuditStore(cfg.DataDir, 0)
		_ = store.Append(cfg.ProjectID, wallet.AuditEvent{
			EventID:       uuid.NewString(),
			Timestamp:     time.Now().UTC().Format(time.RFC3339),
			Action:        "pm_" + req.Action,
			WalletAlias:   alias,
			WalletAddress: resp.WalletAddress,
			Chain:         "polygon",
			Params:        req.Params,
			Status:        status,
			TxHash:        resp.TxHash,
			OrderID:       resp.OrderID,
			DurationMS:    durationMS,
			Error:         errMsg,
			Source:        "polymarket",
		})
	}

	return resp, runErr
}

func runnerEnv(workDir, libRoot string, forDocker bool) []string {
	var env []string
	if forDocker {
		env = append(env, "AEGISS_WORKSPACE="+sandbox.ContainerWorkDir)
		if libRoot != "" {
			env = append(env, "AEGISS_LIBRARY="+sandbox.ContainerLibraryDir)
		}
	} else {
		if workDir != "" {
			env = append(env, "AEGISS_WORKSPACE="+workDir)
		}
		if libRoot != "" {
			env = append(env, "AEGISS_LIBRARY="+libRoot)
		}
	}
	if rpc := strings.TrimSpace(os.Getenv("POLYMARKET_RPC_URL")); rpc != "" {
		env = append(env, "POLYMARKET_RPC_URL="+rpc)
	}
	if rpc := strings.TrimSpace(os.Getenv("WDK_RPC_POLYGON")); rpc != "" {
		env = append(env, "WDK_RPC_POLYGON="+rpc)
	}
	if proxyVars := egressproxy.EnvVars("", "", forDocker); len(proxyVars) > 0 {
		env = append(env, proxyVars...)
	}
	return env
}

func execDockerRunner(ctx context.Context, cfg ToolConfig, req RunnerRequest) (RunnerResponse, error) {
	sb := cfg.Sandbox
	img := sb.PolymarketImage()
	if !sb.PolymarketImageReady(ctx) {
		return RunnerResponse{OK: false, Action: req.Action}, fmt.Errorf(
			"polymarket sandbox image %q not found; build it with: docker build -f Dockerfile.sandbox.polymarket -t %s .",
			img, img,
		)
	}
	reqBytes, err := json.Marshal(req)
	if err != nil {
		return RunnerResponse{OK: false, Action: req.Action}, err
	}
	target := sandbox.Target{
		Scope:         sandbox.ScopeEphemeral,
		OwnerID:       fmt.Sprintf("pm-p%d", cfg.ProjectID),
		ProjectID:     cfg.ProjectID,
		ImageOverride: img,
	}
	res := sb.Exec(ctx, target, sandbox.ExecSpec{
		Cmd:         []string{"node", containerRunnerScript},
		Stdin:       reqBytes,
		Env:         runnerEnv(cfg.WorkDir, cfg.LibraryRoot, true),
		Timeout:     defaultRunnerTimeout,
		MaxOutput:   maxRunnerOutput,
		KillOnAbort: true,
	})
	if res.Err != nil {
		return RunnerResponse{OK: false, Action: req.Action}, fmt.Errorf("polymarket sandbox exec failed: %w", res.Err)
	}
	return decodeRunnerOutput(req.Action, []byte(res.Output), res.ExitCode)
}

func findLocalRunnerScript() (string, error) {
	if p := strings.TrimSpace(os.Getenv("AEGISS_POLYMARKET_RUNNER")); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		return "", fmt.Errorf("AEGISS_POLYMARKET_RUNNER points to missing file: %s", p)
	}
	candidates := []string{
		filepath.Join("scripts", "sandbox-polymarket", "pm-runner.mjs"),
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "scripts", "sandbox-polymarket", "pm-runner.mjs"))
	}
	for _, c := range candidates {
		if abs, err := filepath.Abs(c); err == nil {
			if _, err := os.Stat(abs); err == nil {
				return abs, nil
			}
		}
	}
	return "", errors.New("local pm-runner.mjs not found (set AEGISS_POLYMARKET_RUNNER or run in Docker sandbox mode)")
}

func execLocalRunner(ctx context.Context, cfg ToolConfig, req RunnerRequest) (RunnerResponse, error) {
	scriptPath, err := findLocalRunnerScript()
	if err != nil {
		return RunnerResponse{OK: false, Action: req.Action}, err
	}
	reqBytes, err := json.Marshal(req)
	if err != nil {
		return RunnerResponse{OK: false, Action: req.Action}, err
	}
	runCtx, cancel := context.WithTimeout(ctx, defaultRunnerTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "node", scriptPath)
	cmd.Stdin = bytes.NewReader(reqBytes)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Env = append(os.Environ(), runnerEnv(cfg.WorkDir, cfg.LibraryRoot, false)...)
	if cfg.WorkDir != "" {
		cmd.Dir = cfg.WorkDir
	}
	runErr := cmd.Run()
	exitCode := 0
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			exitCode = ee.ExitCode()
		} else {
			return RunnerResponse{OK: false, Action: req.Action}, fmt.Errorf("run node pm-runner: %w", runErr)
		}
	}
	out := stdout.Bytes()
	if len(bytes.TrimSpace(out)) == 0 && len(bytes.TrimSpace(stderr.Bytes())) > 0 {
		out = stderr.Bytes()
	}
	return decodeRunnerOutput(req.Action, out, exitCode)
}

func decodeRunnerOutput(action string, raw []byte, exitCode int) (RunnerResponse, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return RunnerResponse{OK: false, Action: action}, fmt.Errorf("polymarket runner produced empty output (exit %d)", exitCode)
	}
	// If stdout contains leading log lines, extract the last JSON line.
	candidate := trimmed
	if !json.Valid(candidate) {
		lines := bytes.Split(trimmed, []byte("\n"))
		for i := len(lines) - 1; i >= 0; i-- {
			l := bytes.TrimSpace(lines[i])
			if len(l) > 0 && l[0] == '{' && json.Valid(l) {
				candidate = l
				break
			}
		}
	}
	var resp RunnerResponse
	if err := json.Unmarshal(candidate, &resp); err != nil {
		snippet := wallet.RedactSecrets(string(trimmed))
		if len(snippet) > 400 {
			snippet = snippet[:400]
		}
		return RunnerResponse{OK: false, Action: action}, fmt.Errorf("invalid polymarket runner output (exit %d): %s", exitCode, snippet)
	}
	if resp.Action == "" {
		resp.Action = action
	}
	return resp, nil
}
