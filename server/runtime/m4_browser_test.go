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

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func m4UIEnabled() bool { return os.Getenv("NEXT_PUBLIC_AEGISS_M4_UI") == "1" }

// Drive the same authenticated task page against an isolated database.
func TestM4PriceBrowser(t *testing.T) {
	x := m4Setup(t)
	e := x.task(t)
	bin := os.Getenv("AEGISS_TEST_CLAUDE_BIN")
	if !m4UIEnabled() {
		// The server can still offer the bridge while the Web UI is paused.
		t.Setenv("AEGISS_CLAUDE_CODE_BIN", fakeNativeCLI(t))
		m4Browser(t, x.ctx, x.store, fmt.Sprintf(`
 document.querySelector('iframe').src='/tasks/?project=%d&id=%d&tab=overview'
 await until(()=>doc().querySelector('#concurrency'))
 if(doc().querySelector('details[data-price-comparison]')||/核对与试点|Checks and pilots/.test(doc().body.innerText))throw Error("price comparison entry visible")
 if(doc().defaultView.performance.getEntriesByType("resource").some(r=>r.name.includes("/price-comparisons")))throw Error("price comparisons requested")
 `, e.ProjectID, e.ID))
		if x.calls.Load() != 0 {
			t.Fatal("unexpected model call")
		}
		return
	}
	t.Setenv("AEGISS_CLAUDE_CODE_BIN", bin)
	m4Browser(t, x.ctx, x.store, fmt.Sprintf(`
 document.querySelector('iframe').src='/tasks/?project=%d&id=%d&tab=overview'
 const panel=()=>doc().querySelector('details[data-price-comparison]')
 await until(panel)
 panel().open=true
 await until(()=>panel().querySelector('textarea[name=prices]'))
 const select=panel().querySelector('select[name=backend]')
 if(!select||select.value!=='native'||select.options[1].disabled!==%t)throw Error("backend default or configuration")
 if(!select.options[1].disabled)select.value="claude-code"
 const submit=()=>panel().querySelector("button[type=submit]").click()
 fill(panel().querySelector("textarea"),"free, 0, 0\nfree, 0, 0")
 submit()
 await until(()=>/唯一 ID|unique ID/.test(panel().innerText))
 fill(panel().querySelector("textarea"),"free, 0, 0")
 submit()
 await until(()=>/已加入执行队列|Queued intent/.test(panel().innerText))
 `, e.ProjectID, e.ID, bin == ""))
	n := x.execute(t, e)
	if n.State != "done" || x.calls.Load() != 1 {
		t.Fatal(n.State, n.BlockedReason)
	}
}

func TestM4ExternalBrowser(t *testing.T) {
	x := m4Setup(t)
	fakeNativeCLI(t)
	e := x.task(t)
	if !m4UIEnabled() {
		m4Browser(t, x.ctx, x.store, fmt.Sprintf(`
 document.querySelector('iframe').src='/tasks/?project=%d&id=%d&tab=overview'
 await until(()=>doc().querySelector('#concurrency'))
 if(doc().querySelector('[data-native-jobs]')||/外部智能体|External agents/.test(doc().body.innerText))throw Error("external agent entry visible")
 if(doc().defaultView.performance.getEntriesByType("resource").some(r=>r.name.includes("/native-jobs")))throw Error("native jobs requested")
 `, e.ProjectID, e.ID))
		return
	}
	m4Browser(t, x.ctx, x.store, fmt.Sprintf(`
 document.querySelector('iframe').src='/tasks/?project=%d&id=%d&tab=overview'
 const panel=()=>doc().querySelector('details[data-native-jobs]')
 await until(panel)
 panel().open=true
 const find=s=>panel().querySelector(s)
 await until(()=>find('select[name=backend]'))
 const backend=find('select[name=backend]')
 const submit=()=>find("button[type=submit]")
 if(backend.value!==""||!backend.options[1].disabled||!submit().disabled)throw Error("unsafe defaults")
 backend.value="codex-native"
 backend.dispatchEvent(new Event("change",{bubbles:true}))
 fill(find("textarea[name=instruction]"),"Summarize")
 fill(find("textarea[name=material]"),"chosen data")
 const confirm=()=>find("input[type=checkbox]").click()
 confirm()
 await until(()=>!submit().disabled)
 fill(find("textarea[name=instruction]"),"Summarize again")
 await until(()=>submit().disabled)
 confirm()
 await until(()=>!submit().disabled)
 submit().click()
 await until(()=>/已加入执行队列|Queued intent/.test(panel().innerText))
 if(!submit().disabled)throw Error("authorization reused")
 `, e.ProjectID, e.ID))
	n := x.execute(t, e)
	if n.State != "done" || x.calls.Load() != 0 {
		t.Fatal(n.State, n.BlockedReason)
	}
}

func m4Browser(t *testing.T, ctx context.Context, s *db.AegissStore, steps string) {
	t.Helper()
	// Run against the current static build and a disposable test database.
	chrome := os.Getenv("AEGISS_TEST_CHROME")
	if chrome == "" {
		t.Fatal("set AEGISS_TEST_CHROME to the Chrome or Chromium executable")
	}
	if _, err := os.Stat("../../web/out/tasks/index.html"); err != nil {
		t.Fatal("run npm run build:static in web first")
	}
	engine := execution.Engine{Store: s, DataDir: t.TempDir(), LLMLimiters: execution.NewLimiterCache()}
	live := NewLiveEngine(s, engine, nil)
	defer live.Shutdown()
	h := NewAegissHandler(engine, "test", nil, ResourceBindings{Live: live})
	token := fmt.Sprintf("disposable-%d", time.Now().UnixNano())
	digest := sha256.Sum256([]byte(token))
	if err := s.SaveSession(ctx, digest[:], time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	result := make(chan string, 1)
	mux := http.NewServeMux()
	mux.Handle("/api/", h)
	mux.HandleFunc("/done", func(w http.ResponseWriter, r *http.Request) { result <- r.URL.Query().Get("result") })
	mux.HandleFunc("/test", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: aegissSessionCookie, Path: "/", Value: token, HttpOnly: true})
		fmt.Fprint(w, `<!doctype html><body><iframe src="about:blank" width="1400" height="950"></iframe><script>
 const doc=()=>document.querySelector("iframe").contentDocument
 const delay=()=>new Promise(r=>setTimeout(r,80))
 async function until(f){for(let i=0;i<70;i++){if(f())return;await delay()}throw Error(doc().body.innerText.slice(0,750))}
 function fill(el,value){
 Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el),"value").set.call(el,value)
 el.dispatchEvent(new Event("input",{bubbles:true}))
 }
 async function run(){
`+steps+`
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
	// Let Chrome close its profile and wait for renderer processes before
	// testing.T cleans up the profile directory. Force termination on timeout.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 3 * time.Second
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
}
