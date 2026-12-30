package sandbox

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
)

func TestResolveConfinedBlocksTraversalAndSymlinkEscape(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "tasks", "42")
	outside := filepath.Join(tmp, "secret.txt")
	if err := os.MkdirAll(filepath.Join(root, "i10"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Symlink inside workspace pointing outside
	escapeLink := filepath.Join(root, "i10", "evil.txt")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatal(err)
	}
	// Symlink directory pointing outside
	escapeDir := filepath.Join(root, "escape-dir")
	if err := os.Symlink(tmp, escapeDir); err != nil {
		t.Fatal(err)
	}

	// Valid container paths
	got, ok := ResolveConfined(root, "i10", "/workspace/i10/out.txt")
	if !ok {
		t.Fatalf("expected valid container path to resolve")
	}
	wantReal, _ := filepath.EvalSymlinks(filepath.Join(root, "i10"))
	if got != filepath.Join(wantReal, "out.txt") {
		t.Fatalf("got %q, want %q", got, filepath.Join(wantReal, "out.txt"))
	}

	// Relative path resolves under defaultSubdir
	gotRel, ok := ResolveConfined(root, "i10", "notes.md")
	if !ok || gotRel != filepath.Join(wantReal, "notes.md") {
		t.Fatalf("relative resolve got (%q, %v)", gotRel, ok)
	}

	// Blocked cases: traversal, outside abs path, symlink file, symlink dir + new leaf
	for _, bad := range []string{
		"../../secret.txt",
		"/etc/passwd",
		outside,
		"/workspace/i10/evil.txt",
		"evil.txt",
		"/workspace/escape-dir/secret.txt",
		"/workspace/escape-dir/new-file.txt",
	} {
		if p, ok := ResolveConfined(root, "i10", bad); ok {
			t.Fatalf("expected %q to be rejected, got %q", bad, p)
		}
	}
}

func TestCopyRegularFileSafeSkipsSymlinksAndDeduplicates(t *testing.T) {
	tmp := t.TempDir()
	srcRoot := filepath.Join(tmp, "sessions", "conv-1")
	dstRoot := filepath.Join(tmp, "tasks", "99")
	if err := os.MkdirAll(filepath.Join(srcRoot, "uploads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(srcRoot, "uploads", "targets.txt")
	if err := os.WriteFile(srcFile, []byte("example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(tmp, "jwt.key")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	sym := filepath.Join(srcRoot, "uploads", "link.txt")
	if err := os.Symlink(outside, sym); err != nil {
		t.Fatal(err)
	}

	rel1, err := CopyRegularFileSafe(srcRoot, "/workspace/uploads/targets.txt", dstRoot, "uploads")
	if err != nil || rel1 != "uploads/targets.txt" {
		t.Fatalf("first copy = (%q, %v)", rel1, err)
	}
	rel2, err := CopyRegularFileSafe(srcRoot, "uploads/targets.txt", dstRoot, "uploads")
	if err != nil || rel2 != "uploads/targets-1.txt" {
		t.Fatalf("dedup copy = (%q, %v)", rel2, err)
	}
	if _, err := CopyRegularFileSafe(srcRoot, "uploads/link.txt", dstRoot, "uploads"); err == nil {
		t.Fatalf("expected symlink copy to be rejected")
	}
}

func TestDemuxDockerStream(t *testing.T) {
	var raw bytes.Buffer
	writeFrame := func(kind byte, msg string) {
		var hdr [8]byte
		hdr[0] = kind
		binary.BigEndian.PutUint32(hdr[4:8], uint32(len(msg)))
		raw.Write(hdr[:])
		raw.WriteString(msg)
	}
	writeFrame(1, "hello ")
	writeFrame(2, "warn!")
	writeFrame(1, "world")

	var stdout, stderr bytes.Buffer
	if err := demuxDockerStream(&raw, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "hello world" || stderr.String() != "warn!" {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestHostToContainerAndDataPathMapping(t *testing.T) {
	cfg := Config{
		DataDir:     "/app/data",
		HostDataDir: "/srv/aegiss/data",
	}
	if got := cfg.MapDataPathToHost("/app/data/tasks/12"); got != "/srv/aegiss/data/tasks/12" {
		t.Fatalf("MapDataPathToHost = %q", got)
	}
	if got := HostToContainerPath("/app/data/tasks/12", "/app/data/tasks/12/i7"); got != "/workspace/i7" {
		t.Fatalf("HostToContainerPath = %q", got)
	}
	if got := HostToContainerPath("/app/data/tasks/12", "/app/data/tasks/12"); got != "/workspace" {
		t.Fatalf("HostToContainerPath root = %q", got)
	}
}

func TestManagerContainerIPMap(t *testing.T) {
	m := &Manager{ipMap: map[string]ContainerIdentity{}}
	m.registerContainerIP("172.28.0.5", ContainerIdentity{
		Scope:         ScopeTask,
		OwnerID:       "12",
		ContainerID:   "abc123def456",
		ContainerName: "aegiss-sbx-inst-task-12",
		IP:            "172.28.0.5",
	})
	got, ok := m.ResolveContainerByIP("172.28.0.5:54321")
	if !ok || got.Scope != ScopeTask || got.OwnerID != "12" || got.ContainerID != "abc123def456" {
		t.Fatalf("ResolveContainerByIP failed: ok=%v got=%+v", ok, got)
	}
	// Re-registering same container with a new IP must evict the stale IP.
	m.registerContainerIP("172.28.0.9", ContainerIdentity{
		Scope:         ScopeTask,
		OwnerID:       "12",
		ContainerID:   "new999888777",
		ContainerName: "aegiss-sbx-inst-task-12",
		IP:            "172.28.0.9",
	})
	if _, stale := m.ResolveContainerByIP("172.28.0.5"); stale {
		t.Fatalf("stale IP 172.28.0.5 should have been evicted")
	}
	if got2, ok2 := m.ResolveContainerByIP("172.28.0.9"); !ok2 || got2.ContainerID != "new999888777" {
		t.Fatalf("new IP 172.28.0.9 lookup failed: ok=%v got=%+v", ok2, got2)
	}
	// Explicit eviction by container name.
	m.evictContainerIP("aegiss-sbx-inst-task-12")
	if _, ok3 := m.ResolveContainerByIP("172.28.0.9"); ok3 {
		t.Fatalf("evicted container IP should no longer resolve")
	}
}

func TestConfigFromEnvAllowNetRaw(t *testing.T) {
	t.Setenv("AEGISS_SANDBOX_ALLOW_NET_RAW", "")
	if cfg := ConfigFromEnv(t.TempDir(), ""); cfg.AllowNetRaw {
		t.Fatalf("AllowNetRaw should default to false")
	}
	t.Setenv("AEGISS_SANDBOX_ALLOW_NET_RAW", "true")
	if cfg := ConfigFromEnv(t.TempDir(), ""); !cfg.AllowNetRaw {
		t.Fatalf("AllowNetRaw should respect AEGISS_SANDBOX_ALLOW_NET_RAW=true")
	}
}

func TestEnsureWritableDirMigratesNestedFilesWithoutFollowingSymlinks(t *testing.T) {
	tmp := t.TempDir()
	outside := filepath.Join(tmp, "outside-secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o400); err != nil {
		t.Fatal(err)
	}

	ws := filepath.Join(tmp, "tasks", "99")
	nestedDir := filepath.Join(ws, "findings")
	nestedFile := filepath.Join(nestedDir, "note.txt")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedFile, []byte("migrated"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(nestedDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(nestedDir, 0o755) })

	if err := os.Symlink(outside, filepath.Join(ws, "escape-link")); err != nil {
		t.Fatal(err)
	}

	if err := ensureWritableDir(ws, "1000:1000"); err != nil {
		t.Fatalf("ensureWritableDir: %v", err)
	}

	fi, err := os.Stat(nestedFile)
	if err != nil {
		t.Fatalf("stat nestedFile: %v", err)
	}
	if fi.Mode().Perm()&0o222 != 0o222 {
		t.Fatalf("nested migrated file should be writable, got mode=%o", fi.Mode().Perm())
	}
	outInfo, err := os.Stat(outside)
	if err != nil {
		t.Fatalf("stat outside: %v", err)
	}
	if outInfo.Mode().Perm() != 0o400 {
		t.Fatalf("symlink target outside workspace must stay 0400, got %o", outInfo.Mode().Perm())
	}
}

func TestWrapPGIDCommandDoesNotDetachAndPropagatesExitCode(t *testing.T) {
	pgidFile := filepath.Join(t.TempDir(), "test.pgid")
	cmd := wrapPGIDCommand(pgidFile, []string{"sh", "-c", "echo hi; exit 42"})
	if len(cmd) == 0 || cmd[0] == "setsid" {
		t.Fatalf("wrapPGIDCommand must not wrap with detaching setsid, got %v", cmd)
	}
	if runtime.GOOS == "windows" {
		return
	}
	c := exec.Command(cmd[0], cmd[1:]...)
	out, err := c.CombinedOutput()
	if strings.TrimSpace(string(out)) != "hi" {
		t.Fatalf("expected output 'hi', got %q (err=%v)", string(out), err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 42 {
		t.Fatalf("expected exit code 42, got err=%v", err)
	}
	pidBytes, rerr := os.ReadFile(pgidFile)
	if rerr != nil || strings.TrimSpace(string(pidBytes)) == "" {
		t.Fatalf("expected pgid file to contain PID, got %q err=%v", string(pidBytes), rerr)
	}
}

func TestIsSandboxSourceIPExemptsBridgeGateway(t *testing.T) {
	type ipam = struct {
		Subnet  string `json:"Subnet"`
		Gateway string `json:"Gateway"`
	}
	cases := []struct {
		name    string
		configs []ipam
		gwIP    string
		want    map[string]bool
	}{
		{
			name:    "default 172.30 subnet",
			configs: []ipam{{"172.30.0.0/16", "172.30.0.1"}},
			gwIP:    "172.30.0.1",
			want: map[string]bool{
				"172.30.0.1:51234": false, // host reaching artex via sandbox bridge (Docker 28 port publish)
				"172.30.0.2:40000": true,
				"172.30.5.9:40000": true,
				"127.0.0.1:40000":  false,
				"10.211.55.18:80":  false,
				"172.19.0.1:40000": false,
			},
		},
		{
			name:    "custom 192.168 subnet",
			configs: []ipam{{"192.168.50.0/24", "192.168.50.1"}},
			gwIP:    "192.168.50.1",
			want: map[string]bool{
				"192.168.50.1:1234":  false,
				"192.168.50.7:1234":  true,
				"172.30.0.1:1234":    false,
				"192.168.51.10:1234": false,
			},
		},
		{
			name:    "dual stack IPv4 + IPv6",
			configs: []ipam{{"fd00:a7e::/64", "fd00:a7e::1"}, {"10.233.0.0/16", "10.233.0.1"}},
			gwIP:    "10.233.0.1",
			want: map[string]bool{
				"10.233.0.1:1":     false,
				"[fd00:a7e::1]:1":  false,
				"10.233.1.2:1":     true,
				"[fd00:a7e::22]:1": true,
			},
		},
		{
			name:    "gateway omitted by Docker",
			configs: []ipam{{"10.88.0.0/16", ""}},
			gwIP:    "10.88.0.1",
			want: map[string]bool{
				"10.88.0.1:1": false,
				"10.88.0.2:1": true,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manager{cfg: Config{Mode: ModeDocker}, docker: &dockerClient{}}
			info := &dockerNetworkInspect{}
			info.IPAM.Config = append(info.IPAM.Config, tc.configs...)
			m.recordNetworkCIDRs(info)
			if got := m.GatewayIP(); got != tc.gwIP {
				t.Errorf("GatewayIP() = %q, want %q", got, tc.gwIP)
			}
			for addr, want := range tc.want {
				if got := m.IsSandboxSourceIP(addr); got != want {
					t.Errorf("IsSandboxSourceIP(%q) = %v, want %v", addr, got, want)
				}
			}
		})
	}
}

func TestDockerClientSendsProxyTokenHeader(t *testing.T) {
	const wantToken = "test-docker-proxy-secret"
	var gotPingTok, gotExecTok string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			gotPingTok = r.Header.Get("X-Aegiss-Docker-Token")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/exec/ex1/start"):
			gotExecTok = r.Header.Get("X-Aegiss-Docker-Token")
			rc := http.NewResponseController(w)
			conn, _, err := rc.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = conn.Write([]byte("HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	t.Setenv("AEGISS_DOCKER_PROXY_TOKEN", wantToken)
	cfg := ConfigFromEnv(t.TempDir(), "")
	if cfg.DockerToken != wantToken {
		t.Fatalf("ConfigFromEnv DockerToken = %q, want %q", cfg.DockerToken, wantToken)
	}

	dc, err := newDockerClient(ts.URL, cfg.DockerToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := dc.Ping(context.Background()); err != nil {
		t.Fatalf("Ping failed: %v", err)
	}
	if gotPingTok != wantToken {
		t.Fatalf("Ping X-Aegiss-Docker-Token = %q, want %q", gotPingTok, wantToken)
	}
	stream, err := dc.ExecStartStream(context.Background(), "ex1")
	if err != nil {
		t.Fatalf("ExecStartStream failed: %v", err)
	}
	<-stream.done
	_ = stream.Close()
	if gotExecTok != wantToken {
		t.Fatalf("ExecStartStream X-Aegiss-Docker-Token = %q, want %q", gotExecTok, wantToken)
	}
}

func TestConfigDockerProxyNeedsUpgrade(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want bool
	}{
		{"docker http without token", Config{Mode: ModeDocker, DockerHost: "http://docker-socket-proxy:2375"}, true},
		{"docker tcp without token", Config{Mode: ModeDocker, DockerHost: "tcp://docker-socket-proxy:2375"}, true},
		{"docker http with token", Config{Mode: ModeDocker, DockerHost: "http://docker-socket-proxy:2375", DockerToken: "tok"}, false},
		{"docker unix socket without token", Config{Mode: ModeDocker, DockerHost: "unix:///var/run/docker.sock"}, false},
		{"local mode", Config{Mode: ModeLocal, DockerHost: "http://docker-socket-proxy:2375"}, false},
	}
	for _, tc := range cases {
		if got := tc.cfg.DockerProxyNeedsUpgrade(); got != tc.want {
			t.Errorf("%s: DockerProxyNeedsUpgrade() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestConfigFromEnvNetworkDefaults(t *testing.T) {
	t.Setenv("AEGISS_SANDBOX_TRANSPARENT", "")
	t.Setenv("AEGISS_SANDBOX_DNS", "")
	t.Setenv("AEGISS_SANDBOX_PROXY_URL", "")
	t.Setenv("AEGISS_SANDBOX_NO_PROXY", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	cfg := ConfigFromEnv(t.TempDir(), "")
	if cfg.TransparentGateway {
		t.Fatalf("TransparentGateway should default to false")
	}
	if cfg.GatewayDNSIP != "" || cfg.ProxyURL != "" || cfg.NoProxy != "" {
		t.Fatalf("unexpected default network settings: %+v", cfg)
	}

	t.Setenv("AEGISS_SANDBOX_TRANSPARENT", "true")
	t.Setenv("AEGISS_SANDBOX_DNS", "1.1.1.1")
	t.Setenv("AEGISS_SANDBOX_PROXY_URL", "http://172.17.0.1:7890")
	t.Setenv("AEGISS_SANDBOX_NO_PROXY", "localhost,127.0.0.1")

	cfg = ConfigFromEnv(t.TempDir(), "")
	if !cfg.TransparentGateway || cfg.GatewayDNSIP != "1.1.1.1" || cfg.ProxyURL != "http://172.17.0.1:7890" || cfg.NoProxy != "localhost,127.0.0.1" {
		t.Fatalf("explicit network env override mismatch: %+v", cfg)
	}
}

func TestRecordNetworkCIDRsDoesNotInjectStaleProxy8788(t *testing.T) {
	info := &dockerNetworkInspect{}
	info.IPAM.Config = append(info.IPAM.Config, struct {
		Subnet  string `json:"Subnet"`
		Gateway string `json:"Gateway"`
	}{Subnet: "172.30.0.0/16", Gateway: "172.30.0.1"})

	m := &Manager{cfg: Config{Mode: ModeDocker}, docker: &dockerClient{}}
	m.recordNetworkCIDRs(info)
	if got := m.Config().ProxyURL; got != "" {
		t.Fatalf("expected empty ProxyURL to remain empty, got %q", got)
	}

	mAuto := &Manager{cfg: Config{Mode: ModeDocker, ProxyURL: "auto"}, docker: &dockerClient{}}
	mAuto.recordNetworkCIDRs(info)
	if got := mAuto.Config().ProxyURL; got != "http://172.30.0.1:8788" {
		t.Fatalf("expected ProxyURL=auto to expand, got %q", got)
	}
}

func TestEffectiveProxyConfigAndExecEnvHotReload(t *testing.T) {
	t.Cleanup(egressproxy.ResetGlobal)

	m := &Manager{cfg: Config{Mode: ModeDocker, NoProxy: "internal.corp"}}
	egressproxy.SetGlobal(egressproxy.Config{
		ProxyURL: "http://127.0.0.1:7890",
		NoProxy:  "searxng",
	})
	proxyURL, noProxy := m.EffectiveProxyConfig()
	if proxyURL != "http://host.docker.internal:7890" {
		t.Fatalf("EffectiveProxyConfig proxyURL = %q, want rewritten host.docker.internal", proxyURL)
	}
	if noProxy != "localhost,127.0.0.1,::1,internal.corp,searxng" {
		t.Fatalf("EffectiveProxyConfig noProxy = %q", noProxy)
	}

	env := m.mergeExecProxyEnv([]string{"FOO=bar", "HTTP_PROXY=http://custom:8080"})
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "HTTPS_PROXY=http://host.docker.internal:7890") ||
		!strings.Contains(joined, "HTTP_PROXY=http://custom:8080") ||
		!strings.Contains(joined, "FOO=bar") {
		t.Fatalf("unexpected merged exec env: %v", env)
	}

	// Clearing global proxy emits empty proxy overrides for already-running containers.
	egressproxy.SetGlobal(egressproxy.Config{})
	cleared := m.mergeExecProxyEnv([]string{"FOO=bar"})
	clearedJoined := strings.Join(cleared, "\n")
	if !strings.Contains(clearedJoined, "HTTP_PROXY=\n") && !strings.HasSuffix(clearedJoined, "HTTP_PROXY=") {
		if !strings.Contains(clearedJoined, "HTTP_PROXY=") {
			t.Fatalf("expected cleared proxy vars after removing global proxy, got %v", cleared)
		}
	}

	// Explicit AEGISS_SANDBOX_PROXY_URL overrides global proxy.
	m.cfg.ProxyURL = "http://172.17.0.1:9999"
	egressproxy.SetGlobal(egressproxy.Config{ProxyURL: "http://127.0.0.1:7890"})
	if gotURL, _ := m.EffectiveProxyConfig(); gotURL != "http://172.17.0.1:9999" {
		t.Fatalf("explicit sandbox ProxyURL did not override global proxy: %q", gotURL)
	}
}

func TestEnsureExtraHostsFallbackForLegacyDockerProxy(t *testing.T) {
	t.Cleanup(egressproxy.ResetGlobal)
	egressproxy.SetGlobal(egressproxy.Config{ProxyURL: "http://127.0.0.1:7890"})

	var createCalls int
	var sawExtraHosts []bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/containers/aegiss-sbx-"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not found"}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/networks/"):
			_, _ = w.Write([]byte(`{"Name":"aegiss-sandbox","IPAM":{"Config":[{"Subnet":"172.30.0.0/16","Gateway":"172.30.0.1"}]}}`))
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/containers/create"):
			createCalls++
			raw, _ := io.ReadAll(r.Body)
			var payload map[string]any
			_ = json.Unmarshal(raw, &payload)
			hc, _ := payload["HostConfig"].(map[string]any)
			_, hasExtra := hc["ExtraHosts"]
			sawExtraHosts = append(sawExtraHosts, hasExtra)
			if createCalls == 1 {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"forbidden container create payload: json: unknown field \"ExtraHosts\""}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"cid-123"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/containers/cid-123/json"):
			_, _ = w.Write([]byte(`{"Id":"cid-123","State":{"Running":true}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dc, err := newDockerClient(srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{
		cfg: Config{
			Mode:       ModeDocker,
			Image:      "aegiss-sandbox:local",
			Network:    "aegiss-sandbox",
			DataDir:    t.TempDir(),
			HostDataDir: t.TempDir(),
			User:       "1000:1000",
			InstanceID: "testinst",
			MemoryMB:   512,
			CPUs:       1,
			PidsLimit:  64,
			ShmSizeMB:  64,
			TmpSizeMB:  64,
		},
		docker:        dc,
		states:        map[string]*targetState{},
		statsCache:    map[string]cachedStats{},
		statsInFlight: map[string]struct{}{},
		ipMap:         map[string]ContainerIdentity{},
	}
	m.cfg.HostDataDir = m.cfg.DataDir
	id, err := m.Ensure(t.Context(), Target{Scope: ScopeSession, OwnerID: "1"})
	if err != nil {
		t.Fatalf("Ensure failed: %v", err)
	}
	if id != "cid-123" || createCalls != 2 || len(sawExtraHosts) != 2 || !sawExtraHosts[0] || sawExtraHosts[1] {
		t.Fatalf("unexpected create fallback sequence: id=%q calls=%d sawExtraHosts=%v", id, createCalls, sawExtraHosts)
	}
}

func TestConfigFromEnvDefaultImage(t *testing.T) {
	t.Setenv("AEGISS_SANDBOX_IMAGE", "")
	cfg := ConfigFromEnv(t.TempDir(), "")
	if cfg.Image != "ghcr.io/wingbywings/aegiss-sandbox:latest" {
		t.Fatalf("default Image = %q, want ghcr.io/wingbywings/aegiss-sandbox:latest", cfg.Image)
	}
}

func TestStatusWithStatsInitError(t *testing.T) {
	mgr := NewFailed(Config{Mode: ModeDocker}, errors.New("unsupported docker host scheme"))
	if mgr.Enabled() {
		t.Fatalf("failed manager must not report Enabled() == true")
	}
	if mgr.InitErr() == nil {
		t.Fatalf("expected non-nil InitErr()")
	}
	st := mgr.StatusWithStats(context.Background(), false)
	if st.Mode != ModeDocker || st.Enabled || st.Available || st.Error != "unsupported docker host scheme" {
		t.Fatalf("unexpected status: %+v", st)
	}
}

func TestStatusWithStatsLocalAvailability(t *testing.T) {
	orig := checkLocalCommand
	t.Cleanup(func() { checkLocalCommand = orig })

	mgr, err := New(Config{Mode: ModeLocal})
	if err != nil {
		t.Fatal(err)
	}

	checkLocalCommand = func() (bool, string) {
		return false, "local commands require bubblewrap"
	}
	st := mgr.StatusWithStats(context.Background(), false)
	if st.Available || st.Error != "local commands require bubblewrap" {
		t.Fatalf("expected unavailable local status, got %+v", st)
	}

	checkLocalCommand = func() (bool, string) {
		return true, ""
	}
	st = mgr.StatusWithStats(context.Background(), false)
	if !st.Available || st.Error != "" {
		t.Fatalf("expected available local status, got %+v", st)
	}
}

func TestEnsureHardeningEnvReadonlyRootfsAndFallback(t *testing.T) {
	var createCalls int
	var capturedPayloads []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/containers/aegiss-sbx-"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not found"}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/networks/"):
			_, _ = w.Write([]byte(`{"Name":"aegiss-sandbox","IPAM":{"Config":[{"Subnet":"172.30.0.0/16","Gateway":"172.30.0.1"}]}}`))
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/containers/create"):
			createCalls++
			raw, _ := io.ReadAll(r.Body)
			var payload map[string]any
			_ = json.Unmarshal(raw, &payload)
			capturedPayloads = append(capturedPayloads, payload)
			if createCalls == 1 {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"forbidden container create payload: json: unknown field \"ReadonlyRootfs\""}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"cid-harden"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/containers/cid-harden/json"):
			_, _ = w.Write([]byte(`{"Id":"cid-harden","State":{"Running":true}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dc, err := newDockerClient(srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	m := &Manager{
		cfg: Config{
			Mode:        ModeDocker,
			Image:       "aegiss-sandbox:local",
			Network:     "aegiss-sandbox",
			DataDir:     dir,
			HostDataDir: dir,
			User:        "1000:1000",
			InstanceID:  "hardeninst",
			MemoryMB:    512,
			CPUs:        1,
			PidsLimit:   64,
			ShmSizeMB:   64,
			TmpSizeMB:   64,
		},
		docker:        dc,
		states:        map[string]*targetState{},
		statsCache:    map[string]cachedStats{},
		statsInFlight: map[string]struct{}{},
		ipMap:         map[string]ContainerIdentity{},
	}
	id, err := m.Ensure(t.Context(), Target{Scope: ScopeSession, OwnerID: "99"})
	if err != nil {
		t.Fatalf("Ensure failed: %v", err)
	}
	if id != "cid-harden" || createCalls != 2 || len(capturedPayloads) != 2 {
		t.Fatalf("unexpected fallback sequence: id=%q calls=%d", id, createCalls)
	}
	first := capturedPayloads[0]
	envList, _ := first["Env"].([]any)
	envSet := map[string]bool{}
	for _, item := range envList {
		if s, ok := item.(string); ok {
			envSet[s] = true
			if strings.HasPrefix(s, "PYTHONSAFEPATH=") {
				t.Fatalf("must not set PYTHONSAFEPATH in sandbox env: %q", s)
			}
		}
	}
	for _, wantEnv := range []string{
		"PYTHONPYCACHEPREFIX=/tmp/.aegiss-pycache",
		"PYTHONDONTWRITEBYTECODE=1",
		"GIT_CONFIG_COUNT=3",
		"GIT_CONFIG_KEY_0=core.hooksPath",
		"GIT_CONFIG_VALUE_0=/dev/null",
		"GIT_CONFIG_KEY_1=core.fsmonitor",
		"GIT_CONFIG_VALUE_1=false",
		"GIT_CONFIG_KEY_2=protocol.file.allow",
		"GIT_CONFIG_VALUE_2=user",
	} {
		if !envSet[wantEnv] {
			t.Fatalf("missing required hardened env %q in %v", wantEnv, envList)
		}
	}
	hc1, _ := first["HostConfig"].(map[string]any)
	if ro, _ := hc1["ReadonlyRootfs"].(bool); !ro {
		t.Fatalf("expected first create request to set ReadonlyRootfs=true, got %+v", hc1["ReadonlyRootfs"])
	}
	tmpfs, _ := hc1["Tmpfs"].(map[string]any)
	if _, ok := tmpfs["/tmp"]; !ok {
		t.Fatalf("missing /tmp tmpfs: %+v", tmpfs)
	}
	if v, ok := tmpfs["/var/tmp"].(string); !ok || !strings.Contains(v, "nosuid") || !strings.Contains(v, "nodev") {
		t.Fatalf("missing hardened /var/tmp tmpfs: %+v", tmpfs)
	}
	hc2, _ := capturedPayloads[1]["HostConfig"].(map[string]any)
	if _, exists := hc2["ReadonlyRootfs"]; exists {
		t.Fatalf("expected fallback create request to drop ReadonlyRootfs, got %+v", hc2["ReadonlyRootfs"])
	}
}
