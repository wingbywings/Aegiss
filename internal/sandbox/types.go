package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Mode controls whether agent execution runs locally or inside isolated Docker containers.
type Mode string

const (
	ModeLocal  Mode = "local"
	ModeDocker Mode = "docker"
)

// Scope identifies what owns a sandbox container.
type Scope string

const (
	ScopeTask      Scope = "task"
	ScopeSession   Scope = "session"
	ScopeEphemeral Scope = "ephemeral"
)

// ContainerWorkDir is the canonical workspace mount point inside every sandbox container.
const ContainerWorkDir = "/workspace"

// ContainerLibraryDir is the read-only domain library mount point inside sandbox containers.
const ContainerLibraryDir = "/library"

// ContainerCACertPath is where the recording MITM proxy CA cert is mounted read-only.
const ContainerCACertPath = "/etc/aegiss/ca.crt"

// ContainerSystemCABundlePath is where the merged system + Aegiss MITM CA bundle
// is mounted read-only so static Go binaries and system TLS libraries trust the
// recording proxy without needing root or runtime update-ca-certificates (#218 Phase 3).
const ContainerSystemCABundlePath = "/etc/ssl/certs/ca-certificates.crt"

// Target identifies a logical sandbox instance.
type Target struct {
	Scope         Scope
	OwnerID       string
	ProjectID     int64
	ImageOverride string
	Signer        bool // isolated host-owned signing runner, never a task sandbox
}

func (t Target) Valid() bool {
	return t.Scope != "" && strings.TrimSpace(t.OwnerID) != ""
}

func (t Target) Key() string {
	if t.Signer {
		return "signer:" + string(t.Scope) + ":" + t.OwnerID
	}
	return string(t.Scope) + ":" + t.OwnerID
}

// Config configures the sandbox manager. Env vars supply startup defaults;
// persisted DB settings can override mutable runtime fields via ApplyOverrides.
type Config struct {
	Mode               Mode
	DockerHost         string
	DockerToken        string
	Image              string
	WalletImage        string
	WDKImage           string
	PolymarketImage    string
	Network            string
	Runtime            string
	DataDir            string
	HostDataDir        string
	ProxyURL           string
	NoProxy            string
	CACertPath         string
	SystemCABundlePath string
	TransparentGateway bool
	GatewayDNSIP       string
	MemoryMB           int
	CPUs               float64
	PidsLimit          int
	ShmSizeMB          int
	TmpSizeMB          int
	User               string
	AllowNetRaw        bool
	AutoStopOnComplete bool
	SessionIdleMinutes int
	InstanceID         string
}

// RuntimeOverrides carries settings editable from the Settings UI / API.
type RuntimeOverrides struct {
	Image              *string  `json:"image,omitempty"`
	Network            *string  `json:"network,omitempty"`
	MemoryMB           *int     `json:"memory_mb,omitempty"`
	CPUs               *float64 `json:"cpus,omitempty"`
	PidsLimit          *int     `json:"pids_limit,omitempty"`
	ShmSizeMB          *int     `json:"shm_size_mb,omitempty"`
	Runtime            *string  `json:"runtime,omitempty"`
	AutoStopOnComplete *bool    `json:"auto_stop_on_complete,omitempty"`
	SessionIdleMinutes *int     `json:"session_idle_minutes,omitempty"`
}

// ConfigFromEnv builds a Config from environment variables with safe defaults.
func ConfigFromEnv(dataDir, caCertPath string) Config {
	mode := Mode(strings.ToLower(strings.TrimSpace(os.Getenv("AEGISS_SANDBOX_MODE"))))
	if mode != ModeDocker {
		mode = ModeLocal
	}
	dockerHost := strings.TrimSpace(os.Getenv("AEGISS_DOCKER_HOST"))
	if dockerHost == "" {
		dockerHost = strings.TrimSpace(os.Getenv("DOCKER_HOST"))
	}
	if dockerHost == "" {
		dockerHost = "unix:///var/run/docker.sock"
	}
	hostDataDir := strings.TrimSpace(os.Getenv("AEGISS_HOST_DATA_DIR"))
	if hostDataDir == "" {
		hostDataDir = dataDir
	}
	image := strings.TrimSpace(os.Getenv("AEGISS_SANDBOX_IMAGE"))
	if image == "" {
		image = "ghcr.io/wingbywings/aegiss-sandbox:latest"
	}
	walletImage := strings.TrimSpace(os.Getenv("AEGISS_WALLET_SANDBOX_IMAGE"))
	if walletImage == "" {
		walletImage = "aegiss-sandbox-wallet:local"
	}
	wdkImage := strings.TrimSpace(os.Getenv("AEGISS_WDK_SANDBOX_IMAGE"))
	if wdkImage == "" {
		wdkImage = "aegiss-sandbox-wdk:local"
	}
	polymarketImage := strings.TrimSpace(os.Getenv("AEGISS_POLYMARKET_SANDBOX_IMAGE"))
	if polymarketImage == "" {
		polymarketImage = "aegiss-sandbox-polymarket:local"
	}
	network := strings.TrimSpace(os.Getenv("AEGISS_SANDBOX_NETWORK"))
	if network == "" {
		network = "aegiss-sandbox"
	}
	user := strings.TrimSpace(os.Getenv("AEGISS_SANDBOX_USER"))
	if user == "" {
		user = "1000:1000"
	}
	instanceID := strings.TrimSpace(os.Getenv("AEGISS_SANDBOX_INSTANCE"))
	if instanceID == "" {
		sum := sha256.Sum256([]byte(filepath.Clean(hostDataDir)))
		instanceID = hex.EncodeToString(sum[:4])
	}
	noProxy := strings.TrimSpace(os.Getenv("AEGISS_SANDBOX_NO_PROXY"))
	if noProxy == "" {
		noProxy = strings.TrimSpace(os.Getenv("NO_PROXY"))
	}
	if noProxy == "" {
		noProxy = strings.TrimSpace(os.Getenv("no_proxy"))
	}
	return Config{
		Mode:               mode,
		DockerHost:         dockerHost,
		DockerToken:        strings.TrimSpace(os.Getenv("AEGISS_DOCKER_PROXY_TOKEN")),
		Image:              image,
		WalletImage:        walletImage,
		WDKImage:           wdkImage,
		PolymarketImage:    polymarketImage,
		Network:            network,
		Runtime:            strings.TrimSpace(os.Getenv("AEGISS_SANDBOX_RUNTIME")),
		DataDir:            filepath.Clean(dataDir),
		HostDataDir:        filepath.Clean(hostDataDir),
		ProxyURL:           strings.TrimSpace(os.Getenv("AEGISS_SANDBOX_PROXY_URL")),
		NoProxy:            noProxy,
		CACertPath:         strings.TrimSpace(caCertPath),
		TransparentGateway: envBool("AEGISS_SANDBOX_TRANSPARENT", false),
		GatewayDNSIP:       strings.TrimSpace(os.Getenv("AEGISS_SANDBOX_DNS")),
		MemoryMB:           envInt("AEGISS_SANDBOX_MEMORY_MB", 2048, 256),
		CPUs:               envFloat("AEGISS_SANDBOX_CPUS", 2.0, 0.25),
		PidsLimit:          envInt("AEGISS_SANDBOX_PIDS_LIMIT", 256, 32),
		ShmSizeMB:          envInt("AEGISS_SANDBOX_SHM_MB", 512, 64),
		TmpSizeMB:          envInt("AEGISS_SANDBOX_TMP_MB", 512, 64),
		User:               user,
		AllowNetRaw:        envBool("AEGISS_SANDBOX_ALLOW_NET_RAW", false),
		AutoStopOnComplete: envBool("AEGISS_SANDBOX_AUTO_STOP", true),
		SessionIdleMinutes: envInt("AEGISS_SANDBOX_SESSION_IDLE_MIN", 20, 1),
		InstanceID:         instanceID,
	}
}

func envInt(key string, def, min int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < min {
		return def
	}
	return v
}

func envFloat(key string, def, min float64) float64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v < min {
		return def
	}
	return v
}

func envBool(key string, def bool) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

// ContainerInfo describes one sandbox container for API/UI reporting.
type ContainerIdentity struct {
	Scope         Scope  `json:"scope"`
	OwnerID       string `json:"owner_id"`
	ContainerID   string `json:"container_id"`
	ShortID       string `json:"short_id"`
	ContainerName string `json:"container_name"`
	IP            string `json:"ip"`
}

type ContainerInfo struct {
	FinishedAt       string  `json:"finished_at,omitempty"`
	OOMKilled        bool    `json:"oom_killed,omitempty"`
	ExitCode         *int    `json:"exit_code,omitempty"`
	Scope            Scope   `json:"scope"`
	OwnerID          string  `json:"owner_id"`
	OwnerTitle       string  `json:"owner_title,omitempty"`
	TaskRunning      bool    `json:"task_running,omitempty"`
	Name             string  `json:"name"`
	ContainerID      string  `json:"container_id,omitempty"`
	ShortID          string  `json:"short_id,omitempty"`
	IPAddress        string  `json:"ip_address,omitempty"`
	Image            string  `json:"image"`
	State            string  `json:"state"` // running | exited | created | missing | local | error
	StatusText       string  `json:"status_text,omitempty"`
	CreatedAt        string  `json:"created_at,omitempty"`
	StartedAt        string  `json:"started_at,omitempty"`
	ActiveRuns       int     `json:"active_runs"`
	CPUPercent       float64 `json:"cpu_percent,omitempty"`
	MemUsageBytes    uint64  `json:"mem_usage_bytes,omitempty"`
	MemLimitBytes    uint64  `json:"mem_limit_bytes,omitempty"`
	PidsCurrent      uint64  `json:"pids_current,omitempty"`
	WorkDirContainer string  `json:"work_dir_container"`
	Network          string  `json:"network,omitempty"`
	Runtime          string  `json:"runtime,omitempty"`
	Error            string  `json:"error,omitempty"`
}

// GlobalStatus is returned by GET /api/sandbox/status.
type GlobalStatus struct {
	Mode                    Mode            `json:"mode"`
	Enabled                 bool            `json:"enabled"`
	Available               bool            `json:"available"`
	Error                   string          `json:"error,omitempty"`
	DockerProxyNeedsUpgrade bool            `json:"docker_proxy_needs_upgrade,omitempty"`
	Image                   string          `json:"image"`
	Network                 string          `json:"network"`
	Runtime                 string          `json:"runtime"`
	MemoryMB                int             `json:"memory_mb"`
	CPUs                    float64         `json:"cpus"`
	PidsLimit               int             `json:"pids_limit"`
	ShmSizeMB               int             `json:"shm_size_mb"`
	AutoStopOnComplete      bool            `json:"auto_stop_on_complete"`
	SessionIdleMinutes      int             `json:"session_idle_minutes"`
	Containers              []ContainerInfo `json:"containers"`
}

// ExecSpec describes one command invocation inside a sandbox container.
type ExecSpec struct {
	Cmd         []string
	WorkDir     string // container path; defaults to ContainerWorkDir
	Env         []string
	Stdin       []byte
	Timeout     time.Duration
	MaxOutput   int
	KillOnAbort bool // wrap with PGID tracking so cancel/timeout kills child tree
}

// ExecResult captures the result of a foreground sandbox Exec.
type ExecResult struct {
	Output          string
	OutputTruncated bool
	ExitCode        int
	TimedOut        bool
	Err             error
}

// StreamSession represents a live bidirectional stdio exec inside a sandbox.
type StreamSession struct {
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Stderr io.ReadCloser

	waitFn  func() (int, error)
	closeFn func() error
}

func (s *StreamSession) Wait() (int, error) {
	if s == nil || s.waitFn == nil {
		return 0, nil
	}
	return s.waitFn()
}

func (s *StreamSession) Close() error {
	if s == nil || s.closeFn == nil {
		return nil
	}
	return s.closeFn()
}

type targetCtxKey struct{}

// WithTarget attaches a sandbox Target to ctx.
func WithTarget(ctx context.Context, t Target) context.Context {
	if !t.Valid() {
		return ctx
	}
	return context.WithValue(ctx, targetCtxKey{}, t)
}

// TargetFrom extracts the sandbox Target from ctx, if present.
func TargetFrom(ctx context.Context) (Target, bool) {
	if ctx == nil {
		return Target{}, false
	}
	t, ok := ctx.Value(targetCtxKey{}).(Target)
	if !ok || !t.Valid() {
		return Target{}, false
	}
	return t, true
}

// ContainerName returns a deterministic, Docker-safe container name for target.
func (c Config) ContainerName(t Target) string {
	cleanID := sanitizeToken(t.OwnerID)
	if t.Signer {
		cleanID = "signer-" + cleanID
	}
	return fmt.Sprintf("aegiss-sbx-%s-%s-%s", c.InstanceID, string(t.Scope), cleanID)
}

// DockerProxyNeedsUpgrade reports whether Aegiss is running in Docker sandbox mode
// against a remote/TCP Docker proxy (e.g. legacy unauthenticated docker-socket-proxy)
// without AEGISS_DOCKER_PROXY_TOKEN configured. Once the operator runs host upgrade
// (./update.sh --upgrade), AEGISS_DOCKER_PROXY_TOKEN is populated and this returns false.
func (c Config) DockerProxyNeedsUpgrade() bool {
	if c.Mode != ModeDocker || strings.TrimSpace(c.DockerToken) != "" {
		return false
	}
	host := strings.TrimSpace(c.DockerHost)
	return strings.HasPrefix(host, "http://") || strings.HasPrefix(host, "tcp://")
}

func sanitizeToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "0"
	}
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}
