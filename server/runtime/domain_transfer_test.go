package runtimeapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/execution"
)

func TestDomainTransferHTTP(t *testing.T) {
	x := m4Fixture(t, false)
	status, err := x.store.SchemaStatus(x.ctx)
	m4Check(t, err)
	m4Check(t, execution.BindWorkspace(x.dir, status.InstanceID))
	_, err = x.store.CreateExplorationWithPolicy(x.ctx, x.project, nil, "turbo", "test", 1, 0, true, nil, "en", true, false)
	m4Check(t, err)
	root := filepath.Join(x.dir, "projects", fmt.Sprint(x.project), "workspace")
	m4Check(t, os.MkdirAll(root, 0700))
	m4Check(t, os.WriteFile(filepath.Join(root, "input.txt"), []byte("retained"), 0600))
	call := func(method, path string, body []byte, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/"+path, bytes.NewReader(body))
		if status != 401 {
			req.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "fixture"})
		}
		if status == 206 {
			req.Header.Set("Range", "bytes=1-3")
		}
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		x.handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s got %d want %d", method, path, w.Code, status)
		}
		return w.Body.Bytes()
	}
	wait := func(id, state string) transferStatus {
		t.Helper()
		for i := 0; i < 400; i++ {
			var v transferStatus
			m4Check(t, json.Unmarshal(call("GET", "transfers/"+id, nil, 200), &v))
			if v.State == state {
				return v
			}
			if v.State == "failed" {
				t.Fatalf("transfer failure %s", v.Code)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("transfer timeout")
		return transferStatus{}
	}
	export := fmt.Sprintf("projects/%d/exports", x.project)
	call("POST", export, nil, 401)
	var created struct{ ID, Key string }
	m4Check(t, json.Unmarshal(call("POST", export, nil, 202), &created))
	if created.Key == "" || created.ID == "" {
		t.Fatal("missing key or id")
	}
	ex := "transfers/" + created.ID
	defer call("DELETE", ex, nil, 204)
	wait(created.ID, "ready")
	if bytes.Contains(call("GET", "transfers", nil, 200), []byte(created.Key)) {
		t.Fatal("secret in job list")
	}
	pkg := call("GET", ex+"/download", nil, 200)
	if !bytes.Equal(call("GET", ex+"/download", nil, 206), pkg[1:4]) {
		t.Fatal("bad range")
	}
	var job transferStatus
	m4Check(t, json.Unmarshal(call("POST", "imports", fmt.Appendf(nil, `{"size":%d}`, len(pkg)), 202), &job))
	defer call("DELETE", "transfers/"+job.ID, nil, 204)
	im := "imports/" + job.ID
	call("PUT", im+"/parts/0", pkg[:5], 200)
	call("PUT", im+"/parts/0", pkg[:5], 409)
	call("POST", im+"/preview", nil, 409)
	call("PUT", im+"/parts/5", pkg[5:], 200)
	call("POST", im+"/commit", nil, 409)
	call("POST", im+"/preview", fmt.Appendf(nil, `{"key":%q}`, created.Key), 200)
	v := wait(job.ID, "preview")
	if v.Files != 1 || v.TurboTasks != 1 || v.RestrictedTasks != 0 {
		t.Fatal("expected project file and Turbo task in preview")
	}
	result := call("POST", im+"/commit", []byte(`{"name":"new domain"}`), 200)
	if !bytes.Equal(result, call("POST", im+"/commit", nil, 200)) {
		t.Fatal("duplicate commit")
	}
	m4Check(t, json.Unmarshal(result, &v))
	if v.Project == 0 || v.Project == x.project {
		t.Fatal("project collision")
	}
	tasks, err := x.store.WorkbenchTasks(x.ctx, v.Project)
	m4Check(t, err)
	if len(tasks) != 1 || tasks[0].LatestExecution == nil || !tasks[0].LatestExecution.TurboMode || tasks[0].LatestExecution.RestrictedWrites || tasks[0].LatestExecution.Status != "cancelled" {
		t.Fatal("workbench did not preserve Turbo on the inactive imported task")
	}
	b, err := os.ReadFile(filepath.Join(x.dir, "projects", fmt.Sprint(v.Project), "workspace", "input.txt"))
	m4Check(t, err)
	if string(b) != "retained" {
		t.Fatal("did not restore file")
	}
}

func TestDomainTransferExpiredStorage(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{transferPrefix + "expired", transferPrefix + "current", transferPrefix + "other"} {
		p := filepath.Join(dir, name)
		m4Check(t, os.Mkdir(p, 0700))
		if name == transferPrefix+"other" {
			continue
		}
		marker := filepath.Join(p, ".owner")
		m4Check(t, os.WriteFile(marker, []byte(name), 0600))
		if name == transferPrefix+"expired" {
			old := time.Now().Add(-transferLifetime - time.Hour)
			m4Check(t, os.Chtimes(marker, old, old))
		}
	}
	expireTransferDirs(t.Context(), dir)
	files, err := os.ReadDir(dir)
	m4Check(t, err)
	if len(files) != 2 || files[0].Name() != transferPrefix+"current" || files[1].Name() != transferPrefix+"other" {
		t.Fatal(files)
	}
}
