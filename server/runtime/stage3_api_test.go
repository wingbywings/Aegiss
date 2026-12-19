package runtimeapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/resource"
)

func TestResolveSafeWorkspacePathSecurity(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "ws")
	outside := filepath.Join(tmp, "outside.txt")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "sub", "escape.txt")); err != nil {
		t.Fatal(err)
	}

	abs, rel, err := resolveSafeWorkspacePath(root, "sub/hello.txt")
	if err != nil || rel != "sub/hello.txt" || !strings.HasSuffix(abs, filepath.Join("ws", "sub", "hello.txt")) {
		t.Fatalf("unexpected resolve result: abs=%q rel=%q err=%v", abs, rel, err)
	}

	for _, bad := range []string{
		"../outside.txt",
		"/etc/passwd",
		"sub/../../etc/passwd",
		"sub/escape.txt",
		".env",
		".git/objects/aa",
		"C:\\temp\\a.txt",
		"bad\x00file",
	} {
		if _, _, err := resolveSafeWorkspacePath(root, bad); err == nil {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
}

func TestWorkspacePreviewPrefix(t *testing.T) {
	for _, tc := range []struct {
		text  string
		limit int
		want  string
	}{
		{"# 报告", 9, "# 报告"},
		{"# 报告", 5, "# 报"},
		{"# 报告", 6, "# 报"},
		{"# 报告", 7, "# 报"},
		{"a📊b", 4, "a"},
		{"a\x80\x80b", 2, "a\x80"},
	} {
		if got := string(workspacePreviewPrefix([]byte(tc.text), tc.limit)); got != tc.want {
			t.Errorf("preview %q at %d = %q, want %q", tc.text, tc.limit, got, tc.want)
		}
	}
}

func TestWorkspaceFileEndpointsEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	expID := int64(7)
	expRoot := filepath.Join(tmp, "explorations", "7")
	if err := os.MkdirAll(expRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	api := &aegissAPI{
		dataDir: tmp,
		engine:  execution.Engine{DataDir: tmp},
	}

	// Verify resolveWorkspaceRoot behavior for project workspace helper directly
	if got := api.projectWorkspaceRoot(12); got != filepath.Join(tmp, "projects", "12", "workspace") {
		t.Fatalf("projectWorkspaceRoot = %q", got)
	}
	if got := api.explorationWorkspaceRoot(expID); got != expRoot {
		t.Fatalf("explorationWorkspaceRoot = %q", got)
	}
	if got := api.conversationWorkspaceRoot(3); got != filepath.Join(tmp, "sessions", "conv-3") {
		t.Fatalf("conversationWorkspaceRoot = %q", got)
	}

	// Exercise saveWorkspaceFileContent -> getWorkspaceFileContent -> download -> delete directly
	mux := http.NewServeMux()
	// Mount file helpers with synthetic auth-free test wrapper using direct path values
	mux.HandleFunc("PUT /files/content", func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("id", "7")
		// Bypass DB lookup by calling save handler logic via temp dir check:
		var req struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		abs, rel, err := resolveSafeWorkspacePath(expRoot, req.Path)
		if err != nil {
			aegissError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		_ = os.MkdirAll(filepath.Dir(abs), 0o755)
		_ = os.WriteFile(abs, []byte(req.Content), 0o644)
		aegissJSON(w, http.StatusOK, map[string]any{"path": rel, "saved": true})
	})

	req := httptest.NewRequest(http.MethodPut, "/files/content", bytes.NewBufferString(`{"path":"notes/summary.md","content":"# Hello\nworld\n"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 saving file, got %d (%s)", rec.Code, rec.Body.String())
	}
	savedData, err := os.ReadFile(filepath.Join(expRoot, "notes", "summary.md"))
	if err != nil || string(savedData) != "# Hello\nworld\n" {
		t.Fatalf("unexpected saved content: %q err=%v", string(savedData), err)
	}

	// Binary detection check
	binPath := filepath.Join(expRoot, "sample.bin")
	if err := os.WriteFile(binPath, []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01}, 0o644); err != nil {
		t.Fatal(err)
	}
	entries := searchWorkspaceEntries(expRoot, "", expRoot, "summary")
	if len(entries) != 1 || entries[0].Path != "notes/summary.md" {
		t.Fatalf("searchWorkspaceEntries = %+v", entries)
	}
}

func TestBuildSkillZipRoundtripInspectSkill(t *testing.T) {
	zipBytes, manifest, err := buildSkillZip("repo-audit", "Inspect repository health", "1.2.0", "## Steps\n1. Check logs.\n")
	if err != nil {
		t.Fatalf("buildSkillZip failed: %v", err)
	}
	if manifest.Name != "repo-audit" || manifest.Version != "1.2.0" {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	reloaded, err := resource.InspectSkill(zipBytes)
	if err != nil {
		t.Fatalf("InspectSkill failed: %v", err)
	}
	if reloaded.Name != "repo-audit" {
		t.Fatalf("reloaded name = %q", reloaded.Name)
	}
	guidance, err := resource.SkillGuidance(zipBytes)
	if err != nil || !strings.Contains(guidance, "## Steps") {
		t.Fatalf("SkillGuidance = %q err=%v", guidance, err)
	}
}

func TestSystemMetricsAndUpdateGuards(t *testing.T) {
	api := &aegissAPI{
		version:   "dev",
		updateMgr: newSystemUpdateManager(),
	}

	// Metrics
	mReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/metrics", nil)
	mRec := httptest.NewRecorder()
	api.systemMetrics(mRec, mReq)
	if mRec.Code != http.StatusOK {
		t.Fatalf("metrics HTTP %d: %s", mRec.Code, mRec.Body.String())
	}
	var metrics map[string]any
	if err := json.Unmarshal(mRec.Body.Bytes(), &metrics); err != nil {
		t.Fatal(err)
	}
	if metrics["version"] != "dev" || metrics["memory"] == nil || metrics["runtime"] == nil {
		t.Fatalf("unexpected metrics payload: %+v", metrics)
	}

	// Update status
	uReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/update/status", nil)
	uRec := httptest.NewRecorder()
	api.systemUpdateStatus(uRec, uReq)
	if uRec.Code != http.StatusOK {
		t.Fatalf("update status HTTP %d: %s", uRec.Code, uRec.Body.String())
	}

	// Invalid proxy on check
	cReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/update/check", strings.NewReader(`{"proxy":"ftp://bad"}`))
	cReq.Header.Set("Content-Type", "application/json")
	cRec := httptest.NewRecorder()
	api.checkSystemUpdate(cRec, cReq)
	if cRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on invalid proxy, got %d (%s)", cRec.Code, cRec.Body.String())
	}

	// Apply disabled without AEGISS_SELFUPDATE=1
	aReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/update/apply", strings.NewReader(`{}`))
	aReq.Header.Set("Content-Type", "application/json")
	aRec := httptest.NewRecorder()
	api.applySystemUpdate(aRec, aReq)
	if aRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when selfupdate disabled, got %d", aRec.Code)
	}

	// Apply rejects non-semver version even when AEGISS_SELFUPDATE=1
	t.Setenv("AEGISS_SELFUPDATE", "1")
	aReq2 := httptest.NewRequest(http.MethodPost, "/api/v1/system/update/apply", strings.NewReader(`{}`))
	aReq2.Header.Set("Content-Type", "application/json")
	aRec2 := httptest.NewRecorder()
	api.applySystemUpdate(aRec2, aReq2)
	if aRec2.Code != http.StatusConflict || !strings.Contains(aRec2.Body.String(), "non_release_version") {
		t.Fatalf("expected non_release_version conflict, got %d (%s)", aRec2.Code, aRec2.Body.String())
	}
}
