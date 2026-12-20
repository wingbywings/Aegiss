//go:build m3browser

package runtimeapi

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/execution"
)

func TestM3LocalBrowser(t *testing.T) {
	// Run against the current static build and a disposable test database.
	chrome := os.Getenv("AEGISS_TEST_CHROME")
	if chrome == "" {
		t.Fatal("set AEGISS_TEST_CHROME to the Chrome or Chromium executable")
	}
	if _, err := os.Stat("../../web/out/research/index.html"); err != nil {
		t.Fatal("run npm run build:static in web first")
	}
	ctx, s, p := m3RuntimeFixture(t)
	engine := execution.Engine{Store: s, DataDir: t.TempDir()}
	live := NewLiveEngine(s, engine, nil)
	defer live.Shutdown()
	h := NewAegissHandler(engine, "test", nil, ResourceBindings{Live: live})
	digest := sha256.Sum256([]byte("disposable"))
	if err := s.SaveSession(ctx, digest[:], time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	result := make(chan string, 1)
	mux := http.NewServeMux()
	mux.Handle("/api/", h)
	mux.HandleFunc("/done", func(w http.ResponseWriter, r *http.Request) { result <- r.URL.Query().Get("result") })
	mux.HandleFunc("/test", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: aegissSessionCookie, Path: "/", Value: "disposable", HttpOnly: true})
		fmt.Fprint(w, `<!doctype html><body><iframe src="/research/" width="1400" height="950"></iframe><script>
 const doc=()=>document.querySelector("iframe").contentDocument
 const delay=()=>new Promise(r=>setTimeout(r,80))
 async function until(f){for(let i=0;i<70;i++){if(f())return;await delay()}throw Error(doc().body.innerText.slice(0,750))}
 async function click(a,b){const btn=()=>[...doc().querySelectorAll("button")].find(el=>[a,b].includes(el.innerText.trim())&&!el.disabled);await until(btn);btn().click()}
 async function run(){
 await click("新建计划","New schedule")
 await click("保存并预览","Save and preview")
 await until(()=>/未来三次|Next three/.test(doc().body.innerText))
 await click("确认启用","Enable")
 await click("立即试跑","Run now")
 for(const detail of doc().querySelectorAll("details"))detail.open=true
 await until(()=>doc().querySelector('details a[href*="/tasks/?project="][href*="&id="]')&&/手动试跑|Trial/.test(doc().body.innerText))
 await click("暂停","Pause")
 await until(()=>/已暂停后续触发|Future slots paused/.test(doc().body.innerText))
 return "ok"
 }
 run().catch(String).then(result=>fetch("/done?result="+encodeURIComponent(result)))
 </script>`)
	})
	mux.Handle("/", http.FileServer(http.Dir("../../web/out")))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	run, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	cmd := exec.CommandContext(run, chrome, "--headless", "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--user-data-dir="+t.TempDir(), srv.URL+"/test")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	select {
	case <-run.Done():
		t.Fatal("browser timeout")
	case out := <-result:
		if out != "ok" {
			t.Fatal(out)
		}
	}
	d, err := s.ResearchDashboard(ctx, p.Project, 0)
	if err != nil || len(d.Plans) != 1 || d.Plans[0].Enabled || len(d.Fires) != 1 {
		t.Fatal(err, d)
	}
}
