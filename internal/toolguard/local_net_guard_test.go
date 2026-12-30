package toolguard

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
)

func TestExtractLocalPortsAndPostgresDSN(t *testing.T) {
	if got := ExtractLocalPortsFromListen("127.0.0.1:8585, 0.0.0.0:8686, [::1]:8585"); !reflect.DeepEqual(got, []int{8585, 8686}) {
		t.Fatalf("ExtractLocalPortsFromListen = %v, want [8585 8686]", got)
	}
	cases := []struct {
		dsn  string
		want int
	}{
		{"dbname=aegiss", 5432},
		{"host=127.0.0.1 port=5433 dbname=aegiss sslmode=disable", 5433},
		{"host=/var/run/postgresql dbname=aegiss", 5432},
		{"host=db.internal.example port=5432 dbname=aegiss", 0},
		{"postgres://aegiss:secret@localhost:5434/aegiss?sslmode=disable", 5434},
		{"postgresql://aegiss:secret@127.0.0.1/aegiss", 5432},
		{"postgresql://aegiss:secret@postgres:5432/aegiss", 0},
		{"postgresql://aegiss:secret@[::1]:5435/aegiss", 5435},
	}
	for _, tc := range cases {
		if got := ExtractLocalPortFromPostgresDSN(tc.dsn); got != tc.want {
			t.Errorf("ExtractLocalPortFromPostgresDSN(%q) = %d, want %d", tc.dsn, got, tc.want)
		}
	}
	got := CollectProtectedLocalPorts("127.0.0.1:8585", "postgres://u:p@127.0.0.1:5433/db")
	if !reflect.DeepEqual(got, []int{5433, 8585}) {
		t.Fatalf("CollectProtectedLocalPorts = %v, want [5433 8585]", got)
	}
}

func TestMacOSSandboxBlocksProtectedLocalPortOnly(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS sandbox-exec test")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not found")
	}
	srvBlocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("BLOCKED_SECRET"))
	}))
	defer srvBlocked.Close()
	srvAllowed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ALLOWED_OK"))
	}))
	defer srvAllowed.Close()

	_, blockedPortStr, err := net.SplitHostPort(srvBlocked.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	blockedPorts := ExtractLocalPortsFromListen("127.0.0.1:" + blockedPortStr)
	prev := ProtectedLocalPorts()
	SetProtectedLocalPorts(blockedPorts)
	t.Cleanup(func() { SetProtectedLocalPorts(prev) })

	dir := t.TempDir()
	tc := &actool.ToolContext{WorkingDir: dir}
	ctx := WithWorkspace(context.Background(), dir)

	resBlocked, _ := NewBash().Call(ctx, []byte(`{"command":"curl -sS --max-time 2 `+srvBlocked.URL+`"}`), tc)
	if !resBlocked.IsError || strings.Contains(resBlocked.Flatten(), "BLOCKED_SECRET") {
		t.Fatalf("expected protected port to be blocked, got isError=%v out=%q", resBlocked.IsError, resBlocked.Flatten())
	}

	resAllowed, _ := NewBash().Call(ctx, []byte(`{"command":"curl -sS --max-time 2 `+srvAllowed.URL+`"}`), tc)
	if resAllowed.IsError || resAllowed.Flatten() != "ALLOWED_OK" {
		t.Fatalf("expected unprotected port to succeed, got isError=%v out=%q", resAllowed.IsError, resAllowed.Flatten())
	}
}
