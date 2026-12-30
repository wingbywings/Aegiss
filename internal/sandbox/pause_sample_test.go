package sandbox

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPauseResourceInspectionIsReadOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("unexpected sandbox change")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Id":"0123456789abcdef","State":{"Status":"exited","Running":false,"StartedAt":"2026-01-01T00:00:01Z","FinishedAt":"2026-01-01T00:00:10Z","OOMKilled":true,"ExitCode":143},"HostConfig":{"Memory":2147483648}}`))
	}))
	defer srv.Close()
	mgr := newTestDockerManager(t, srv.URL)
	info, err := mgr.Inspect(t.Context(), Target{Scope: ScopeTask, OwnerID: "12"}, false)
	if err != nil || info.ExitCode == nil || *info.ExitCode != 143 || !info.OOMKilled || info.StartedAt == "" || info.FinishedAt == "" || info.MemLimitBytes != 2147483648 {
		t.Fatal(err, info)
	}
}
