package egressproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/http/httpproxy"
)

const (
	EnvGlobalProxy = "AEGISS_GLOBAL_PROXY"
	EnvNoProxy     = "AEGISS_NO_PROXY"
)

var (
	ErrNotConfigured    = errors.New("egressproxy: global proxy not configured")
	ErrInvalidProxy     = errors.New("egressproxy: invalid proxy URL")
	ErrProxyRefused     = errors.New("egressproxy: proxy connection refused")
	ErrProxyAuth        = errors.New("egressproxy: proxy authentication failed")
	ErrProxyNetwork     = errors.New("egressproxy: proxy connection failed")
	ErrProxyTimeout     = errors.New("egressproxy: proxy request timed out")
	ErrProxyUnreachable = errors.New("egressproxy: upstream unreachable via proxy")
)

// Config configures the instance-wide Agent outbound proxy.
type Config struct {
	ProxyURL string
	NoProxy  string
}

var (
	globalMu         sync.RWMutex
	globalConfigured bool
	globalCfg        Config

	checkURL = "https://cp.cloudflare.com/generate_204"
)

// SetGlobal atomically updates the active process-wide outbound proxy settings.
func SetGlobal(cfg Config) {
	globalMu.Lock()
	globalCfg = Config{
		ProxyURL: strings.TrimSpace(cfg.ProxyURL),
		NoProxy:  strings.TrimSpace(cfg.NoProxy),
	}
	globalConfigured = true
	globalMu.Unlock()
}

// ResetGlobal clears any SetGlobal override so Global falls back to process
// environment variables. Intended for tests.
func ResetGlobal() {
	globalMu.Lock()
	globalCfg = Config{}
	globalConfigured = false
	globalMu.Unlock()
}

// Global returns the active global proxy configuration, falling back to
// AEGISS_GLOBAL_PROXY and AEGISS_NO_PROXY when SetGlobal has not been called.
func Global() Config {
	globalMu.RLock()
	configured := globalConfigured
	cfg := globalCfg
	globalMu.RUnlock()
	if configured {
		return cfg
	}
	return Config{
		ProxyURL: strings.TrimSpace(os.Getenv(EnvGlobalProxy)),
		NoProxy:  strings.TrimSpace(os.Getenv(EnvNoProxy)),
	}
}

// ValidateProxyURL validates an optional proxy URL (empty means direct).
// Supported schemes are http, https, socks5, and socks5h. Credentials are never
// included in returned error messages.
func ValidateProxyURL(raw string) (*url.URL, error) {
	if strings.ContainsAny(raw, "\x00\r\n") {
		return nil, fmt.Errorf("%w: contains invalid control characters", ErrInvalidProxy)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if strings.ContainsAny(raw, "\t ") {
		return nil, fmt.Errorf("%w: contains invalid whitespace", ErrInvalidProxy)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed URL", ErrInvalidProxy)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("%w: scheme must be http, https, socks5, or socks5h", ErrInvalidProxy)
	}
	if u.Hostname() == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%w: must include host without path, query, or fragment", ErrInvalidProxy)
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("%w: port must be between 1 and 65535", ErrInvalidProxy)
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return nil, fmt.Errorf("%w: port cannot be empty", ErrInvalidProxy)
	}
	return u, nil
}

// EffectiveNoProxy returns the active NO_PROXY list by combining overrideNoProxy,
// Global().NoProxy, or process NO_PROXY / no_proxy when both are empty.
func EffectiveNoProxy(overrideNoProxy string) string {
	g := Global().NoProxy
	if strings.TrimSpace(overrideNoProxy) != "" || g != "" {
		return MergeNoProxy(overrideNoProxy, g)
	}
	if v := strings.TrimSpace(os.Getenv("NO_PROXY")); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("no_proxy"))
}

// MergeNoProxy joins comma-separated bypass entries, trimming whitespace and
// removing case-exact duplicates while preserving order.
func MergeNoProxy(parts ...string) string {
	seen := make(map[string]struct{})
	var out []string
	for _, part := range parts {
		for _, item := range strings.Split(part, ",") {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			if _, ok := seen[trimmed]; ok {
				continue
			}
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return strings.Join(out, ",")
}

// ResolveForURL resolves the proxy URL for target according to precedence:
// overrideProxy -> Global().ProxyURL (honoring EffectiveNoProxy & loopback bypass)
// -> process HTTP_PROXY / HTTPS_PROXY / NO_PROXY.
func ResolveForURL(overrideProxy string, target *url.URL) (*url.URL, error) {
	if target == nil {
		return nil, nil
	}
	if trimmed := strings.TrimSpace(overrideProxy); trimmed != "" {
		return url.Parse(trimmed)
	}
	if g := Global(); g.ProxyURL != "" {
		cfg := &httpproxy.Config{
			HTTPProxy:  g.ProxyURL,
			HTTPSProxy: g.ProxyURL,
			NoProxy:    EffectiveNoProxy(""),
		}
		return cfg.ProxyFunc()(target)
	}
	return httpproxy.FromEnvironment().ProxyFunc()(target)
}

// ResolveForRequest resolves the proxy URL for an outbound HTTP request.
func ResolveForRequest(overrideProxy string, req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	return ResolveForURL(overrideProxy, req.URL)
}

// ProxyFunc returns an http.Transport.Proxy callback honoring overrideProxy,
// the active global proxy, and process environment variables.
func ProxyFunc(overrideProxy string) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		return ResolveForRequest(overrideProxy, req)
	}
}

// RewriteForDocker rewrites loopback proxy hosts (localhost, 127.0.0.1, ::1,
// 0.0.0.0, ::) to host.docker.internal so containers reach the host proxy.
func RewriteForDocker(rawProxy string) string {
	trimmed := strings.TrimSpace(rawProxy)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" {
		return trimmed
	}
	host := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
	switch host {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0", "::":
		if port := u.Port(); port != "" {
			u.Host = net.JoinHostPort("host.docker.internal", port)
		} else {
			u.Host = "host.docker.internal"
		}
		return u.String()
	default:
		return trimmed
	}
}

// EnvVars builds standard HTTP(S)_PROXY / ALL_PROXY / NO_PROXY environment
// variables for subprocesses or Docker sandbox containers. Returns nil when no
// proxy is active.
func EnvVars(overrideProxy, overrideNoProxy string, forDockerContainer bool) []string {
	proxyURL := strings.TrimSpace(overrideProxy)
	if proxyURL == "" {
		proxyURL = Global().ProxyURL
		if forDockerContainer {
			proxyURL = RewriteForDocker(proxyURL)
		}
	}
	if proxyURL == "" {
		return nil
	}
	noProxy := MergeNoProxy("localhost,127.0.0.1,::1", overrideNoProxy, Global().NoProxy)
	return []string{
		"HTTP_PROXY=" + proxyURL,
		"HTTPS_PROXY=" + proxyURL,
		"http_proxy=" + proxyURL,
		"https_proxy=" + proxyURL,
		"ALL_PROXY=" + proxyURL,
		"all_proxy=" + proxyURL,
		"NODE_USE_ENV_PROXY=1",
		"NO_PROXY=" + noProxy,
		"no_proxy=" + noProxy,
	}
}

// ClearEnvVars returns empty proxy variable assignments so long-lived sandbox
// containers stop inheriting stale proxy variables after global proxy removal.
func ClearEnvVars() []string {
	return []string{
		"HTTP_PROXY=",
		"HTTPS_PROXY=",
		"http_proxy=",
		"https_proxy=",
		"ALL_PROXY=",
		"all_proxy=",
		"NODE_USE_ENV_PROXY=",
	}
}

// Reason maps an error from ValidateProxyURL or Check to a stable diagnostic code.
func Reason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrNotConfigured):
		return "proxy_not_configured"
	case errors.Is(err, ErrInvalidProxy):
		return "proxy_invalid"
	case errors.Is(err, ErrProxyRefused):
		return "proxy_refused"
	case errors.Is(err, ErrProxyAuth):
		return "proxy_auth"
	case errors.Is(err, ErrProxyNetwork):
		return "proxy_network"
	case errors.Is(err, ErrProxyTimeout):
		return "proxy_timeout"
	default:
		return "proxy_unreachable"
	}
}

// Check verifies connectivity through cfg.ProxyURL against an external probe URL.
func Check(ctx context.Context, cfg Config) error {
	raw := strings.TrimSpace(cfg.ProxyURL)
	if raw == "" {
		return ErrNotConfigured
	}
	pu, err := ValidateProxyURL(raw)
	if err != nil {
		return err
	}
	tr := &http.Transport{
		Proxy:               http.ProxyURL(pu),
		TLSHandshakeTimeout: 8 * time.Second,
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		Timeout:   15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checkURL, nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrProxyUnreachable, err)
	}
	req.Header.Set("User-Agent", "Aegiss")

	resp, err := client.Do(req)
	if err != nil {
		return classifyCheckError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusProxyAuthRequired {
		return fmt.Errorf("%w: proxy returned HTTP 407", ErrProxyAuth)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return nil
	}
	return fmt.Errorf("%w: probe returned HTTP %d", ErrProxyUnreachable, resp.StatusCode)
}

func classifyCheckError(err error) error {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return fmt.Errorf("%w: %v", ErrProxyTimeout, err)
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "proxy authentication") || strings.Contains(lower, "407") {
		return fmt.Errorf("%w: %v", ErrProxyAuth, err)
	}
	if errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(lower, "connection refused") {
		return fmt.Errorf("%w: %v", ErrProxyRefused, err)
	}
	if strings.Contains(lower, "proxyconnect") || strings.Contains(lower, "socks connect") {
		return fmt.Errorf("%w: %v", ErrProxyNetwork, err)
	}
	return fmt.Errorf("%w: %v", ErrProxyUnreachable, err)
}
