package sandbox

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRequestIdleStopStopsIdleTaskContainer(t *testing.T) {
	mgr, stops := newIdleStopManager(t)
	target := Target{Scope: ScopeTask, OwnerID: "35"}
	mgr.RequestIdleStop(target)
	waitForCount(t, stops, 1)
}

func TestRequestIdleStopWaitsForActiveRun(t *testing.T) {
	mgr, stops := newIdleStopManager(t)
	target := Target{Scope: ScopeTask, OwnerID: "35"}
	mgr.Acquire(target)
	mgr.RequestIdleStop(target)
	time.Sleep(50 * time.Millisecond)
	if stops.Load() != 0 {
		t.Fatal("stopped container while a run was still active")
	}
	mgr.Release(target)
	waitForCount(t, stops, 1)
}

func TestAcquireDoesNotCancelPendingIdleStop(t *testing.T) {
	mgr, stops := newIdleStopManager(t)
	target := Target{Scope: ScopeTask, OwnerID: "35"}
	mgr.Acquire(target)
	mgr.RequestIdleStop(target)
	mgr.Acquire(target)
	mgr.Release(target)
	time.Sleep(50 * time.Millisecond)
	if stops.Load() != 0 {
		t.Fatal("stopped container before the late run released")
	}
	mgr.Release(target)
	waitForCount(t, stops, 1)
}

func TestClearIdleStopCancelsPendingStop(t *testing.T) {
	mgr, stops := newIdleStopManager(t)
	target := Target{Scope: ScopeTask, OwnerID: "35"}
	mgr.Acquire(target)
	mgr.RequestIdleStop(target)
	mgr.ClearIdleStop(target)
	mgr.Release(target)
	time.Sleep(80 * time.Millisecond)
	if stops.Load() != 0 {
		t.Fatal("stopped container after resume cleared idle-stop")
	}
}

func TestReconcileOnStartupStopsLeftoverTaskContainer(t *testing.T) {
	var stops, removes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1.43/_ping":
			w.WriteHeader(http.StatusOK)
		case strings.Contains(r.URL.Path, "/networks/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Name":"aegiss-sandbox","IPAM":{"Config":[{"Subnet":"172.30.0.0/16","Gateway":"172.30.0.1"}]}}`))
		case strings.Contains(r.URL.Path, "/containers/json"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "task35", "State": "running", "Labels": map[string]string{labelScope: "task", labelOwnerID: "35"}},
				{"Id": "gone", "State": "running", "Labels": map[string]string{labelScope: "task", labelOwnerID: "99"}},
				{"Id": "eph", "State": "running", "Labels": map[string]string{labelScope: "ephemeral", labelOwnerID: "wdk-p3"}},
			})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/stop"):
			stops.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete:
			removes.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	mgr := newTestDockerManager(t, srv.URL)
	if err := mgr.ReconcileOnStartup(t.Context(), map[string]bool{"35": true}, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if stops.Load() != 1 {
		t.Fatalf("stopped leftover containers = %d, want 1", stops.Load())
	}
	if removes.Load() != 2 {
		t.Fatalf("removed orphans = %d, want 2", removes.Load())
	}
}

func newIdleStopManager(t *testing.T) (*Manager, *atomic.Int32) {
	t.Helper()
	var stops atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/stop") {
			stops.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return newTestDockerManager(t, srv.URL), &stops
}

func newTestDockerManager(t *testing.T, dockerURL string) *Manager {
	t.Helper()
	dc, err := newDockerClient(dockerURL, "")
	if err != nil {
		t.Fatal(err)
	}
	return &Manager{
		cfg: Config{
			Mode:               ModeDocker,
			Image:              "aegiss-sandbox:local",
			Network:            "aegiss-sandbox",
			DataDir:            t.TempDir(),
			HostDataDir:        t.TempDir(),
			InstanceID:         "test",
			AutoStopOnComplete: true,
		},
		docker:        dc,
		states:        map[string]*targetState{},
		statsCache:    map[string]cachedStats{},
		statsInFlight: map[string]struct{}{},
		ipMap:         map[string]ContainerIdentity{},
	}
}

func waitForCount(t *testing.T, n *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if n.Load() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("got %d, want %d", n.Load(), want)
}
