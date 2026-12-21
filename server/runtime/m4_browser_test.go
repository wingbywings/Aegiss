//go:build m3browser

package runtimeapi

import (
	"fmt"
	"os"
	"testing"
)

// Drive the same authenticated task page against an isolated database.
func TestM4PriceBrowser(t *testing.T) {
	x := m4Setup(t)
	e := x.task(t)
	externalUI := os.Getenv("NEXT_PUBLIC_AEGISS_M4_UI") == "1"
	bin := os.Getenv("AEGISS_TEST_CLAUDE_BIN")
	if !externalUI {
		// The server can still offer the bridge while the Web UI is paused.
		bin = fakeNativeCLI(t)
	}
	t.Setenv("AEGISS_CLAUDE_CODE_BIN", bin)
	researchBrowser(t, x.ctx, x.store, fmt.Sprintf(`
 document.querySelector('iframe').src='/tasks/?project=%d&id=%d&tab=overview'
 const panel=()=>doc().querySelector('details[data-price-comparison]')
 await until(panel)
 panel().open=true
 await until(()=>panel().querySelector('textarea[name=prices]'))
 const select=panel().querySelector('select[name=backend]')
 if(%t){
   if(!select||select.value!=='native'||select.options[1].disabled!==%t)throw Error("backend default or configuration")
   if(!select.options[1].disabled)select.value="claude-code"
 }else if(select||panel().innerText.includes("Claude Code"))throw Error("external price settings visible")
 const submit=()=>panel().querySelector("button[type=submit]").click()
 fill(panel().querySelector("textarea"),"free, 0, 0\nfree, 0, 0")
 submit()
 await until(()=>/唯一 ID|unique ID/.test(panel().innerText))
 fill(panel().querySelector("textarea"),"free, 0, 0")
 submit()
 await until(()=>/已加入执行队列|Queued intent/.test(panel().innerText))
 `, e.ProjectID, e.ID, externalUI, bin == ""))
	n := x.execute(t, e)
	if n.State != "done" || x.calls.Load() != 1 {
		t.Fatal(n.State, n.BlockedReason)
	}
}

func TestM4ExternalBrowser(t *testing.T) {
	x := m4Setup(t)
	fakeNativeCLI(t)
	e := x.task(t)
	if os.Getenv("NEXT_PUBLIC_AEGISS_M4_UI") != "1" {
		researchBrowser(t, x.ctx, x.store, fmt.Sprintf(`
 document.querySelector('iframe').src='/tasks/?project=%d&id=%d&tab=overview'
 const price=()=>doc().querySelector('details[data-price-comparison]')
 await until(price)
 price().open=true
 await until(()=>price().querySelector('textarea[name=prices]'))
 if(doc().querySelector('[data-native-jobs]')||/外部智能体|External agents/.test(doc().body.innerText))throw Error("external agent entry visible")
 if(doc().defaultView.performance.getEntriesByType("resource").some(r=>r.name.includes("/native-jobs")))throw Error("native jobs requested")
 `, e.ProjectID, e.ID))
		return
	}
	researchBrowser(t, x.ctx, x.store, fmt.Sprintf(`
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
