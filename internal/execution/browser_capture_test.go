package execution

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/resource"
)

func TestBrowserCaptureBounds(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	cfg := AssemblyConfig{WorkDir: t.TempDir(), DefaultSubdir: "i1"}
	if err := os.Mkdir(filepath.Join(cfg.WorkDir, "i1"), 0700); err != nil {
		t.Fatal(err)
	}
	obs := &browserObservation{Command: "screenshot", capture: data.Bytes()}
	file, err := saveBrowserCapture(cfg, obs)
	if err != nil || !strings.HasPrefix(file, "i1/browser-") {
		t.Fatal(file, err)
	}
	raw, err := os.ReadFile(filepath.Join(cfg.WorkDir, file))
	if err != nil || !bytes.Equal(data.Bytes(), raw) {
		t.Fatal("capture mismatch")
	}
	for _, bad := range []browserObservation{
		{Command: "screenshot", capture: raw[:32]},
		{Command: "pdf", capture: raw},
		{Command: "pdf", capture: make([]byte, 4<<20+1)},
		{Command: "screenshot", capture: raw, Failed: true},
		{Command: "screenshot", capture: raw, Notice: "login_page"},
	} {
		if _, err := saveBrowserCapture(cfg, &bad); err == nil {
			t.Fatal("accepted invalid export")
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(cfg.WorkDir, "outside")); err != nil {
		t.Fatal(err)
	}
	cfg.DefaultSubdir = "outside"
	if _, err := saveBrowserCapture(cfg, obs); err == nil {
		t.Fatal("escaped task root")
	}
	for _, bad := range []browserCommand{{Command: "viewport", Value: "0"}, {Command: "screenshot", Ref: "../file"}, {Command: "pdf", Value: "temp.pdf"}, {Command: "tab-select", Value: "3"}} {
		if bad.valid() {
			t.Fatal(bad)
		}
	}
}

func TestReActBrowserExports(t *testing.T) {
	tag := os.Getenv("AEGISS_TEST_BROWSER_IMAGE")
	if tag == "" {
		t.Skip("set AEGISS_TEST_BROWSER_IMAGE to a local v3 worker")
	}
	ctx, store := openStage1TestStore(t)
	if err := store.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := store.CreateProject(ctx, "Browser", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<button>Test</button><script>console.warn("fixture")</script>`))
	}))
	defer fixture.Close()
	roots := x509.NewCertPool()
	roots.AddCert(fixture.Certificate())
	site, err := resource.OpenBrowserSite(p.ID, fixture.URL+"/", []string{"/next"}, roots)
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	id, err := ResolveDockerWorker(ctx, tag)
	if err != nil {
		t.Fatal(err)
	}
	src, err := OpenBrowserSource(ctx, p.ID, id)
	if err != nil || !src.extended {
		t.Fatal("missing v3 image", err)
	}
	e := &Engine{BrowserSite: site, Browser: src, Store: store}
	cfg := AssemblyConfig{CurrentEngine: func() *Engine { return e }, ProjectID: p.ID, TaskID: 1, AgentRole: "worker", WorkDir: t.TempDir(), Store: store}
	skill, err := store.AgentSkills(ctx, p.ID, "worker", 0)
	if err != nil || len(skill) != 1 {
		t.Fatal(err)
	}
	browser := cfg.workerBrowser(ctx, nil, skill[0])
	if browser == nil {
		t.Fatal("missing grant")
	}
	defer browser.Close()
	act := func(cmd browserCommand) (o struct {
		browserObservation
		File string `json:"file"`
	}) {
		raw, _ := json.Marshal(map[string]browserCommand{"browser": cmd})
		res, err := browser.run(ctx, raw, nil)
		if err != nil || res.IsError || len(res.Flatten()) > 12000 || json.Unmarshal([]byte(res.Flatten()), &o) != nil || o.Failed {
			t.Fatalf("%s: %v %.200s", cmd.Command, err, res.Flatten())
		}
		if cmd.Command == "screenshot" || cmd.Command == "pdf" || cmd.Command == "video-stop" || cmd.Command == "tracing-stop" {
			if f, err := os.Stat(filepath.Join(cfg.WorkDir, o.File)); err != nil || f.Size() == 0 || o.File == "" {
				t.Fatal("missing export", o.File, err)
			}
		}
		return
	}
	open := act(browserCommand{Command: "open"})
	ref := regexp.MustCompile(`button.*?ref=(e[0-9]+)`).FindStringSubmatch(open.Snapshot)
	if len(ref) != 2 {
		t.Fatal(open.Snapshot)
	}
	act(browserCommand{Command: "screenshot", Ref: ref[1]})
	act(browserCommand{Command: "tracing-start"})
	act(browserCommand{Command: "video-start"})
	act(browserCommand{Command: "viewport", Value: "mobile"})
	act(browserCommand{Command: "screenshot"})
	act(browserCommand{Command: "pdf"})
	act(browserCommand{Command: "video-stop"})
	act(browserCommand{Command: "tracing-stop"})
	if logs := act(browserCommand{Command: "console"}); !strings.Contains(logs.Diagnostics, "fixture") {
		t.Fatal(logs.Diagnostics)
	}
	if _, err := browser.cli.act(browserCommand{Command: "tab-new", URL: fixture.URL + "/outside"}); err == nil {
		t.Fatal("outside scope")
	}
	if next := act(browserCommand{Command: "tab-new", URL: fixture.URL + "/next"}); next.Tabs != 2 || next.Active != 1 || next.URL != fixture.URL+"/next" {
		t.Fatal(next)
	}
	if first := act(browserCommand{Command: "tab-select", Value: "0"}); first.URL != site.Start {
		t.Fatal(first)
	}
	if last := act(browserCommand{Command: "tab-close"}); last.Tabs != 1 || last.URL != fixture.URL+"/next" {
		t.Fatal(last)
	}
}
