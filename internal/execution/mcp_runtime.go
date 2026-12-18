package execution

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/mcp"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/toolguard"
	"github.com/wingbywings/Aegiss/mcphttp"
)

// MCPRunInfo carries optional runtime execution context (workspace, scratch dir)
// for stdio MCP subprocesses and skill attribution.
type MCPRunInfo struct {
	WorkDir   string
	TmpDir    string
	ProjectID int64
	TaskID    int64
	RunID     int64
}

type mcpRunInfoKey struct{}

// WithMCPRunInfo attaches MCPRunInfo to ctx for downstream MCP/tool execution.
func WithMCPRunInfo(ctx context.Context, info MCPRunInfo) context.Context {
	return context.WithValue(ctx, mcpRunInfoKey{}, info)
}

// MCPRunInfoFrom retrieves MCPRunInfo attached to ctx, if any.
func MCPRunInfoFrom(ctx context.Context) MCPRunInfo {
	if ctx == nil {
		return MCPRunInfo{}
	}
	v, _ := ctx.Value(mcpRunInfoKey{}).(MCPRunInfo)
	return v
}

// MCPClientCloser abstracts stdio, Streamable HTTP, and legacy SSE MCP clients.
type MCPClientCloser interface {
	Tools(context.Context) ([]actool.CoreTool, error)
	Close() error
}

type stdioRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type stdioRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *stdioRPCError  `json:"error"`
}

type stdioRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *stdioRPCError) Error() string {
	return fmt.Sprintf("mcp rpc error %d: %s", e.Code, e.Message)
}

type stdioRemoteTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type tailBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func newTailBuffer(limit int) *tailBuffer { return &tailBuffer{limit: limit} }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(p) >= t.limit {
		t.buf = append(t.buf[:0], p[len(p)-t.limit:]...)
		return len(p), nil
	}
	if excess := len(t.buf) + len(p) - t.limit; excess > 0 {
		copy(t.buf, t.buf[excess:])
		t.buf = t.buf[:len(t.buf)-excess]
	}
	t.buf = append(t.buf, p...)
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

const maxSandboxBrowserMCPPerTarget = 2

var (
	sandboxBrowserSlotsMu sync.Mutex
	sandboxBrowserSlots   = map[string]chan struct{}{}
	lookPathFunc          = exec.LookPath
)

func acquireSandboxBrowserSlot(ctx context.Context, targetKey string) (func(), error) {
	sandboxBrowserSlotsMu.Lock()
	ch, ok := sandboxBrowserSlots[targetKey]
	if !ok {
		ch = make(chan struct{}, maxSandboxBrowserMCPPerTarget)
		sandboxBrowserSlots[targetKey] = ch
	}
	sandboxBrowserSlotsMu.Unlock()
	select {
	case ch <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-ch }) }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type stdioMCPClient struct {
	server      string
	w           io.Writer
	mu          sync.Mutex
	nextID      int
	pending     map[int]chan stdioRPCResponse
	closeCh     chan struct{}
	once        sync.Once
	cmd         *exec.Cmd
	stream      *sandbox.StreamSession
	stdin       io.Closer
	stderr      *tailBuffer
	releaseSlot func()
	closeOnce   sync.Once
}

func newStdioMCPClient(ctx context.Context, mgr *sandbox.Manager, server, workDir, command string, env map[string]string, args ...string) (*stdioMCPClient, error) {
	if mgr != nil {
		if err := mgr.InitErr(); err != nil {
			return nil, fmt.Errorf("docker sandbox initialization failed: %w", err)
		}
		if mgr.Enabled() {
			if target, ok := sandbox.TargetFrom(ctx); ok {
				return newSandboxStdioMCPClient(ctx, mgr, target, server, workDir, command, env, args...)
			}
			return nil, errors.New("missing sandbox target")
		}
	}
	cmd := exec.Command(command, args...)
	if strings.TrimSpace(workDir) != "" {
		cmd.Dir = workDir
	}
	var extraEnv []string
	if tmpDir := strings.TrimSpace(MCPRunInfoFrom(ctx).TmpDir); tmpDir != "" {
		extraEnv = append(extraEnv, toolguard.TempEnvForDir(tmpDir)...)
	} else if strings.TrimSpace(workDir) != "" {
		extraEnv = toolguard.EnsureTempEnv(workDir, nil)
	}
	for k, v := range env {
		extraEnv = append(extraEnv, k+"="+v)
	}
	if proxyEnv := egressproxy.EnvVars("", "", false); len(proxyEnv) > 0 {
		extraEnv = toolguard.MergeEnv(proxyEnv, extraEnv)
	}
	if len(extraEnv) > 0 {
		cmd.Env = toolguard.MergeEnv(os.Environ(), extraEnv)
	}
	if err := toolguard.ConfineLocal(ctx, cmd, extraEnv); err != nil {
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr := newTailBuffer(4096)
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &stdioMCPClient{
		server:  server,
		w:       stdin,
		pending: map[int]chan stdioRPCResponse{},
		closeCh: make(chan struct{}),
		cmd:     cmd,
		stdin:   stdin,
		stderr:  stderr,
	}
	go c.readLoop(stdout)
	if err := c.initialize(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func newSandboxStdioMCPClient(ctx context.Context, mgr *sandbox.Manager, target sandbox.Target, server, workDir, command string, env map[string]string, args ...string) (*stdioMCPClient, error) {
	var releaseSlot func()
	if strings.Contains(strings.ToLower(server), "playwright") && target.Scope == sandbox.ScopeTask {
		rel, err := acquireSandboxBrowserSlot(ctx, target.Key())
		if err != nil {
			return nil, fmt.Errorf("wait browser sandbox slot for %s: %w", target.Key(), err)
		}
		releaseSlot = rel
	}
	containerWorkDir := sandbox.ContainerWorkDir
	if strings.TrimSpace(workDir) != "" {
		containerWorkDir = sandbox.HostToContainerPath(mgr.Config().LocalRootFor(target), workDir)
	}
	effProxy, _ := mgr.EffectiveProxyConfig()
	sandboxProxyURL := stripURLCredentials(effProxy)
	adaptedArgs := adaptSandboxMCPArgs(args, sandboxProxyURL)
	envSlice := buildSandboxMCPEnv(mgr, env)
	stream, err := mgr.ExecStream(ctx, target, sandbox.ExecSpec{
		Cmd:     append([]string{command}, adaptedArgs...),
		WorkDir: containerWorkDir,
		Env:     envSlice,
	})
	if err != nil {
		if releaseSlot != nil {
			releaseSlot()
		}
		return nil, err
	}
	stderr := newTailBuffer(4096)
	go func() { _, _ = io.Copy(stderr, stream.Stderr) }()
	c := &stdioMCPClient{
		server:      server,
		w:           stream.Stdin,
		pending:     map[int]chan stdioRPCResponse{},
		closeCh:     make(chan struct{}),
		stream:      stream,
		stdin:       stream.Stdin,
		stderr:      stderr,
		releaseSlot: releaseSlot,
	}
	go c.readLoop(stream.Stdout)
	if err := c.initialize(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func resolveStdioMCPCommand(mgr *sandbox.Manager, command string, args []string) (string, []string) {
	out := append([]string(nil), args...)
	if filepath.Base(strings.TrimSpace(command)) != "npx" {
		return command, out
	}
	pkgIdx := -1
	hasYes := false
	for i, arg := range out {
		if arg == "-y" || arg == "--yes" {
			hasYes = true
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if arg == "@playwright/mcp" || strings.HasPrefix(arg, "@playwright/mcp@") {
			pkgIdx = i
		}
		break
	}
	if pkgIdx < 0 {
		return command, out
	}
	if mgr != nil && mgr.Enabled() {
		rest := make([]string, 0, len(out)-1)
		for i, arg := range out {
			if i == pkgIdx || (i < pkgIdx && (arg == "-y" || arg == "--yes")) {
				continue
			}
			rest = append(rest, arg)
		}
		return "playwright-mcp", rest
	}
	if bin, err := lookPathFunc("playwright-mcp"); err == nil && strings.TrimSpace(bin) != "" {
		rest := make([]string, 0, len(out)-1)
		for i, arg := range out {
			if i == pkgIdx || (i < pkgIdx && (arg == "-y" || arg == "--yes")) {
				continue
			}
			rest = append(rest, arg)
		}
		return bin, rest
	}
	if !hasYes {
		out = append([]string{"-y"}, out...)
	}
	return command, out
}

func adaptSandboxMCPArgs(args []string, sandboxProxyURL string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--proxy-server" && i+1 < len(args) {
			val := args[i+1]
			i++
			if isLoopbackProxyTarget(val) {
				if sandboxProxyURL != "" {
					out = append(out, "--proxy-server", sandboxProxyURL)
				}
				continue
			}
			out = append(out, "--proxy-server", val)
			continue
		}
		if strings.HasPrefix(arg, "--proxy-server=") {
			val := strings.TrimPrefix(arg, "--proxy-server=")
			if isLoopbackProxyTarget(val) {
				if sandboxProxyURL != "" {
					out = append(out, "--proxy-server="+sandboxProxyURL)
				}
				continue
			}
			out = append(out, arg)
			continue
		}
		out = append(out, arg)
	}
	return out
}

func isLoopbackProxyTarget(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.Trim(strings.TrimSpace(u.Hostname()), "[]"))
	if h == "localhost" || h == "0.0.0.0" || h == "::" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return true
	}
	return false
}

func stripURLCredentials(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.User = nil
	return u.String()
}

func buildSandboxMCPEnv(mgr *sandbox.Manager, userEnv map[string]string) []string {
	merged := make(map[string]string, len(userEnv)+8)
	hostCA := ""
	if mgr != nil {
		hostCA = strings.TrimSpace(mgr.Config().CACertPath)
	}
	for k, v := range userEnv {
		if isHostCAPathOverride(k, v, hostCA) {
			continue
		}
		merged[k] = v
	}
	if mgr != nil {
		if effProxy, effNoProxy := mgr.EffectiveProxyConfig(); effProxy != "" {
			for _, kv := range mgr.ProxyEnvWithURL(effProxy) {
				if k, v, ok := strings.Cut(kv, "="); ok {
					merged[k] = v
				}
			}
			if effNoProxy != "" {
				merged["NO_PROXY"] = effNoProxy
				merged["no_proxy"] = effNoProxy
			}
		}
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+merged[k])
	}
	return out
}

func isHostCAPathOverride(key, val, hostCA string) bool {
	switch key {
	case "NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE", "CURL_CA_BUNDLE", "REQUESTS_CA_BUNDLE", "GIT_SSL_CAINFO":
		v := strings.TrimSpace(val)
		if v == "" {
			return true
		}
		if hostCA != "" && v == hostCA {
			return true
		}
	}
	return false
}

func (c *stdioMCPClient) readLoop(r io.Reader) {
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			var resp stdioRPCResponse
			if json.Unmarshal(line, &resp) == nil && resp.ID != 0 {
				c.mu.Lock()
				ch := c.pending[resp.ID]
				delete(c.pending, resp.ID)
				c.mu.Unlock()
				if ch != nil {
					ch <- resp
				}
			}
		}
		if err != nil {
			break
		}
	}
	c.once.Do(func() { close(c.closeCh) })
}

func (c *stdioMCPClient) writeLocked(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = c.w.Write(data)
	return err
}

func (c *stdioMCPClient) notify(method string, params any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writeLocked(stdioRPCRequest{JSONRPC: "2.0", Method: method, Params: params})
}

func (c *stdioMCPClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan stdioRPCResponse, 1)
	c.pending[id] = ch
	err := c.writeLocked(stdioRPCRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.closeCh:
		if msg := c.stderr.String(); msg != "" {
			return nil, fmt.Errorf("mcp: connection closed (%s)", msg)
		}
		return nil, fmt.Errorf("mcp: connection closed")
	case resp := <-ch:
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	}
}

func (c *stdioMCPClient) initialize(ctx context.Context) error {
	_, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "aegiss", "version": "1.0"},
	})
	if err != nil {
		return err
	}
	return c.notify("notifications/initialized", map[string]any{})
}

func (c *stdioMCPClient) Tools(ctx context.Context) ([]actool.CoreTool, error) {
	raw, err := c.call(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var res struct {
		Tools []stdioRemoteTool `json:"tools"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	out := make([]actool.CoreTool, 0, len(res.Tools))
	for _, rt := range res.Tools {
		out = append(out, c.wrap(rt))
	}
	return out, nil
}

func (c *stdioMCPClient) wrap(rt stdioRemoteTool) actool.CoreTool {
	schema := rt.InputSchema
	if schema == nil {
		schema = map[string]any{"type": "object"}
	}
	full := mcp.ToolName(c.server, rt.Name)
	return actool.Build(actool.Spec{
		Name:        full,
		Description: rt.Description,
		Schema:      schema,
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.AskUser("call MCP tool " + full + "?")
		},
		Run: func(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
			var args any
			if len(in) > 0 {
				_ = json.Unmarshal(in, &args)
			}
			raw, err := c.call(ctx, "tools/call", map[string]any{"name": rt.Name, "arguments": args})
			if err != nil {
				return actool.Errorf("Error: " + err.Error()), nil
			}
			var res struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
				IsError bool `json:"isError"`
			}
			if err := json.Unmarshal(raw, &res); err != nil {
				return actool.Errorf("Error: bad MCP response: " + err.Error()), nil
			}
			var text strings.Builder
			for _, blk := range res.Content {
				text.WriteString(blk.Text)
			}
			return actool.Result{
				Content: []llm.ContentBlock{llm.TextBlock(actool.Capture(tc, text.String()))},
				IsError: res.IsError,
			}, nil
		},
	})
}

func (c *stdioMCPClient) Close() error {
	c.closeOnce.Do(func() {
		if c.stdin != nil {
			_ = c.stdin.Close()
		}
		if c.stream != nil {
			_ = c.stream.Close()
		}
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
			_, _ = c.cmd.Process.Wait()
		}
		if c.releaseSlot != nil {
			c.releaseSlot()
		}
	})
	return nil
}

// MCPConnection resolves only the pinned domain credential. Never write the token to the
// catalog or attach it to a connection reused by another domain.
func (e Engine) MCPConnection(ctx context.Context, m *db.MCPServer) (*db.MCPServer, error) {
	if m.BearerID == 0 {
		return m, nil
	}
	if e.Store == nil || len(m.ProjectIDs) != 1 || (m.Transport != "http" && m.Transport != "sse") || m.Insecure || !strings.HasPrefix(strings.ToLower(m.URL), "https://") {
		return nil, db.ErrCredentialUnavailable
	}
	ref := credential.Reference{ProjectID: m.ProjectIDs[0], ID: m.BearerID, Version: m.BearerVersion, Purpose: "http.bearer"}
	secret, err := e.Store.ResolveCredential(ctx, e.MCPVault, ref)
	if err != nil {
		return nil, err
	}
	defer secret.Clear()
	value := secret.Bytes()
	defer clear(value)
	connection := *m
	connection.Env = make(map[string]string, len(m.Env)+1)
	maps.Copy(connection.Env, m.Env)
	connection.Env["Authorization"] = "Bearer " + string(value)
	return &connection, nil
}

// ConnectMCPServer connects to one configured MCP server using its transport.
func ConnectMCPServer(ctx context.Context, m *db.MCPServer, mgr *sandbox.Manager, workDir string) (MCPClientCloser, error) {
	if m == nil {
		return nil, errors.New("mcp server is nil")
	}
	switch m.Transport {
	case "stdio":
		if strings.TrimSpace(m.Command) == "" {
			return nil, errors.New("stdio transport missing command")
		}
		cmd, args := resolveStdioMCPCommand(mgr, m.Command, m.Args)
		return newStdioMCPClient(ctx, mgr, m.Name, workDir, cmd, m.Env, args...)
	case "http":
		if strings.TrimSpace(m.URL) == "" {
			return nil, errors.New("http transport missing url")
		}
		return mcphttp.New(ctx, m.Name, m.URL, m.Env, m.Insecure)
	case "sse":
		if strings.TrimSpace(m.URL) == "" {
			return nil, errors.New("sse transport missing url")
		}
		return mcphttp.NewSSE(ctx, m.Name, m.URL, m.Env, m.Insecure)
	default:
		return nil, fmt.Errorf("unknown mcp transport %q", m.Transport)
	}
}

// DiscoverMCPServerTools connects to srv, fetches its live tools/list catalog,
// and returns normalized cache records (without modifying DB directly unless the
// caller saves them via Store.CacheMCPTools).
func DiscoverMCPServerTools(ctx context.Context, srv *db.MCPServer, mgr *sandbox.Manager, defaultWorkDir string) ([]db.MCPToolCache, error) {
	if mgr == nil {
		mgr = sandbox.Default()
	}
	workDir := defaultWorkDir
	if mgr != nil && mgr.Enabled() && srv != nil && srv.Transport == "stdio" {
		if _, hasTarget := sandbox.TargetFrom(ctx); !hasTarget {
			ephemeral := sandbox.Target{Scope: sandbox.ScopeEphemeral, OwnerID: fmt.Sprintf("mcp-discover-%d", time.Now().UnixNano())}
			ctx = sandbox.WithTarget(ctx, ephemeral)
			workDir = mgr.Config().LocalRootFor(ephemeral)
			defer func() {
				rctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = mgr.Remove(rctx, ephemeral)
				_ = os.RemoveAll(workDir)
			}()
		}
	}
	cl, err := ConnectMCPServer(toolguard.WithWorkspace(ctx, workDir), srv, mgr, workDir)
	if err != nil {
		return nil, err
	}
	defer cl.Close()
	ts, err := cl.Tools(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]db.MCPToolCache, 0, len(ts))
	for _, t := range ts {
		out = append(out, db.MCPToolCache{Name: t.Name(), Description: t.Description()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	log.Printf("[mcp] %s discovered %d tools", srv.Name, len(out))
	return out, nil
}
