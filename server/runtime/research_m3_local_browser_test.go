//go:build m3browser

package runtimeapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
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

func TestM3LocalBrowser(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	researchBrowser(t, ctx, s, `
 await click("新建计划","New schedule")
 await click("保存并预览","Save and preview")
 await until(()=>/未来三次|Next three/.test(doc().body.innerText))
 await click("确认启用","Enable")
 await until(()=>/已启用周期计划|Schedule enabled/.test(doc().body.innerText))
 await click("修改周期","Edit schedule")
 await until(()=>doc().querySelector("select[name=frequency]"))
 await interval("hours","4")
 await click("保存并保持启用","Save and keep enabled")
 await until(()=>/每隔 4 小时|Every 4 hours/.test(doc().body.innerText))
 await click("立即执行一次","Run now")
 for(const detail of doc().querySelectorAll("details"))detail.open=true
 await until(()=>doc().querySelector('details a[href*="/tasks/?project="][href*="&id="]')&&/手动试跑|Trial/.test(doc().body.innerText))
 await click("暂停","Pause")
 await until(()=>/已暂停后续触发|Future slots paused/.test(doc().body.innerText))
`)
	d, err := s.ResearchDashboard(ctx, p.Project, 0)
	if err != nil || len(d.Plans) != 1 || d.Plans[0].Enabled || d.Plans[0].Config.Interval == nil || *d.Plans[0].Config.Interval != (db.ResearchInterval{Unit: "hours", Every: 4}) || len(d.Fires) != 1 {
		t.Fatal(err, d)
	}
}

func researchBrowser(t *testing.T, ctx context.Context, s *db.AegissStore, steps string) {
	t.Helper()
	// Run against the current static build and a disposable test database.
	chrome := os.Getenv("AEGISS_TEST_CHROME")
	if chrome == "" {
		t.Fatal("set AEGISS_TEST_CHROME to the Chrome or Chromium executable")
	}
	if _, err := os.Stat("../../web/out/research/index.html"); err != nil {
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
		fmt.Fprint(w, `<!doctype html><body><iframe src="/research/" width="1400" height="950"></iframe><script>
 const doc=()=>document.querySelector("iframe").contentDocument
 const delay=()=>new Promise(r=>setTimeout(r,80))
 async function until(f){for(let i=0;i<70;i++){if(f())return;await delay()}throw Error(doc().body.innerText.slice(0,750))}
 async function click(a,b){const btn=()=>[...doc().querySelectorAll("button")].find(el=>[a,b].includes(el.innerText.trim())&&!el.disabled);await until(btn);btn().click()}
 function fill(el,value){
 Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el),"value").set.call(el,value)
 el.dispatchEvent(new Event("input",{bubbles:true}))
 }
 async function interval(unit,n){
 const choice=doc().querySelector("select[name=frequency]")
 choice.value=unit
 choice.dispatchEvent(new Event("change",{bubbles:true}))
 const every=()=>doc().querySelector("input[name=every]")
 await until(every)
 fill(every(),n)
 if(unit==="days")fill(doc().querySelector("input[name=at]"),"11:30")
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

func TestP15ResearchBrowser(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	calls := planningFixture(t, s)
	dep, err := s.PublishDomainArtifact(ctx, p.Project, db.DomainArtifact{Name: "analysis tools", Path: "analysis.zip"}, []byte{80, 75, 0, 1})
	if err != nil {
		t.Fatal(err)
	}
	guide, err := s.PublishDomainArtifact(ctx, p.Project, db.DomainArtifact{Name: "analysis guide", Path: "guide.md"}, []byte("guide"))
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"manual", "template", "ai"} {
		t.Run(mode, func(t *testing.T) {
			researchBrowser(t, ctx, s, `
 const mode="`+mode+`"
 const field=id=>doc().getElementById(id)
 const subject=()=>doc().querySelector('[aria-label="研究对象 1"],[aria-label="Subjects 1"]')
 if(mode==="manual")document.querySelector("iframe").width="390"
 await click("新建连续研究","New research series")
 if(mode==="ai"){
 await click("填入示例","Use example")
 await click("生成研究草稿","Generate draft")
 await until(()=>field("research-title")?.value==="Weekly tools")
 if(subject().value!=="编辑器 A"||doc().querySelector("input[type=time]")?.value!=="14:30")throw Error("lost AI fields")
 }else{
 if(mode==="manual"){
 await click("手动配置","Manual setup")
 await until(subject)
 fill(doc().querySelector('[aria-label="关注内容 1"],[aria-label="Measures 1"]'),"价格, 美元")
 }else{
 await click("从模板创建","Use a template")
 const card=()=>[...doc().querySelectorAll("button")].find(b=>/开源项目|Open-source projects/.test(b.innerText))
 await until(card)
 card().click()
 await until(subject)
 }
 fill(subject(),"中文, A:B")
 if(mode==="manual")await interval("days","3")
 else await interval("hours","8")
 }
 fill(field("research-title"),mode+"-test")
 await click("选择已有成果","Choose published files")
 const item=()=>doc().querySelectorAll("input[name=dependencyArtifact]")[mode==="template"?0:1]
 await until(item)
 item().click()
 await until(()=>doc().querySelector("select[name=inheritArtifact]"))
 if(!(mode==="template"?/引用资料|Reference material/:/导入工作区|Import into workspace/).test(doc().body.innerText)) throw Error("wrong input mode")
 if(mode==="manual"){
 const inherit=doc().querySelector("select[name=inheritArtifact]")
 inherit.value="latest"
 inherit.dispatchEvent(new Event("change",{bubbles:true}))
 }
 await click("预览研究计划","Preview plan")
 await until(()=>/确认第一期研究计划|Review your first period/.test(doc().body.innerText))
 if(!doc().body.innerText.includes(mode==="template"?"analysis guide":"analysis tools"))throw Error("missing preview")
 if(mode==="manual"&&doc().documentElement.scrollWidth>doc().documentElement.clientWidth)throw Error("preview overflows on mobile")
 await click("返回修改","Back to edit")
 await until(()=>field("research-title")?.value===mode+"-test")
 await click("预览研究计划","Preview plan")
 const pause=()=>[...doc().querySelectorAll("label")].find(l=>/仅创建|Create paused/.test(l.innerText))
 await until(pause)
 pause().click()
 const early=doc().querySelector('input[name=early]')
 if(!early||early.checked)throw Error("early enable must be explicit")
 if(mode==="manual")early.click()
 await click("确认创建","Confirm creation")
 await until(()=>doc().location.pathname==="/tasks/")
 `)
			all, err := s.ListResearch(ctx, p.Project)
			if err != nil || all[0].Title != mode+"-test" {
				t.Fatal(err, all)
			}
			periods, err := s.ResearchPeriods(ctx, p.Project, all[0].ID)
			if err != nil || len(periods) != 1 || periods[0].ExplorationID == nil {
				t.Fatal("period", err)
			}
			exp, err := s.GetExploration(ctx, *periods[0].ExplorationID)
			if err != nil || exp.Status != "paused" {
				t.Fatal("unconfirmed launch", err)
			}
			var frozen db.FrozenResearchInput
			if err = json.Unmarshal(periods[0].FrozenInput, &frozen); err != nil {
				t.Fatal(err)
			}
			expectedID := dep.ID
			if mode == "template" {
				expectedID = guide.ID
			}
			if len(exp.Dependencies) != 1 || len(frozen.Dependencies) != 1 || exp.Dependencies[0].ArtifactID != expectedID || exp.Dependencies[0].Inherit != true || exp.Dependencies[0].Import != (mode != "template") || exp.Dependencies[0].Latest != (mode == "manual") {
				t.Fatal("dependencies", exp.Dependencies)
			}
			dashboard, err := s.ResearchDashboard(ctx, p.Project, 0)
			if err != nil || len(dashboard.Plans) == 0 || dashboard.Plans[0].Series != all[0].ID || dashboard.Plans[0].Enabled != (mode == "manual") || dashboard.Plans[0].WaitingForBaseline != (mode == "manual") {
				t.Fatal("draft", err, dashboard.Plans)
			}
			cfg := dashboard.Plans[0].Config
			if mode == "ai" {
				if cfg.Schedule.At != "14:30" || len(cfg.Schedule.Weekdays) != 1 || cfg.Schedule.Weekdays[0] != 3 {
					t.Fatal(cfg)
				}
			} else {
				interval := map[string]db.ResearchInterval{"manual": {Unit: "days", Every: 3, At: "11:30"}, "template": {Unit: "hours", Every: 8}}[mode]
				if cfg.Interval == nil || *cfg.Interval != interval || frozen.Interval == nil || *frozen.Interval != interval {
					t.Fatal("interval", cfg, frozen.Interval)
				}
			}
			want := map[string]int{"ai": 2, "template": 4, "manual": 1}
			if len(frozen.Scope.Metrics) != want[mode] || mode != "ai" && frozen.Scope.Products[0].Name != "中文, A:B" || mode == "ai" && frozen.Weekly == nil {
				t.Fatal(frozen)
			}
		})
	}
	if calls.Load() != 1 {
		t.Fatal("unexpected AI calls", calls.Load())
	}
}

func TestP15DraftScheduleBrowser(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	_, _, _, err := s.CreateResearch(ctx, db.ResearchStart{ProjectID: p.Project, Title: "in progress", Scope: db.ResearchScope{Products: []db.ResearchProductRef{{ID: "a", Name: "one"}}, Metrics: []db.ResearchMetricRef{{ID: "price", Name: "price"}}}, DraftTimezone: "UTC", Interval: &db.ResearchInterval{Unit: "hours", Every: 6}, Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	researchBrowser(t, ctx, s, `
 await until(()=>/每隔 6 小时|Every 6 hours/.test(doc().body.innerText))
 const buttons=()=>[...doc().querySelectorAll("button")].filter(el=>["提前启用","Enable now","立即执行一次","Run now"].includes(el.innerText.trim()))
 await until(()=>buttons().length===2)
 const actions=buttons()
 if(!actions[0].disabled||actions[1].disabled)throw Error("baseline guard: "+doc().body.innerText)
 await click("修改周期","Edit schedule")
 await until(()=>doc().querySelector("input[name=every]")?.value==="6")
 await interval("days","2")
 await click("保存并预览","Save and preview")
 await until(()=>/每隔 2 天 11:30|Every 2 days at 11:30/.test(doc().body.innerText))
 await click("提前启用","Enable now")
 await until(()=>/等待对比基准|Waiting for baseline/.test(doc().body.innerText))
 if(!buttons()[0]?.disabled)throw Error("trial while waiting")
 await click("暂停","Pause")
 await until(()=>/已暂停后续触发|Future slots paused/.test(doc().body.innerText))
 `)
	d, err := s.ResearchDashboard(ctx, p.Project, 0)
	if err != nil || len(d.Plans) != 1 || d.Plans[0].Enabled || len(d.Fires) != 0 || d.Plans[0].Revision != 4 {
		t.Fatal(err, d)
	}
}

func TestP15TaskDependenciesBrowser(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	if _, err := s.PublishDomainArtifact(ctx, p.Project, db.DomainArtifact{Name: "scripts", Path: "analysis.zip"}, []byte{80, 75, 0, 1}); err != nil {
		t.Fatal(err)
	}
	researchBrowser(t, ctx, s, `
 await until(()=>doc().querySelector("button"))
 document.querySelector("iframe").src="/tasks/"
 await until(()=>doc().location.pathname==="/tasks/")
 await click("新建任务","New task")
 await click("选择已有成果","Choose published files")
 await until(()=>doc().querySelector("input[name=dependencyArtifact]"))
 doc().querySelector("input[name=dependencyArtifact]").click()
 await until(()=>/导入工作区|Import into workspace/.test(doc().body.innerText))
 if(new FormData(doc().querySelector("#task-goal").form).get("artifact"))throw Error("dependency changed acceptance")
 if(doc().querySelector("select[name=inheritArtifact]"))throw Error("research settings on general task")
 if(doc().querySelector("input[name=importArtifact]"))throw Error("file program can be pinned without import")
 `)
}

func TestP15TaskLabelsBrowser(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	if _, err := s.CreateExploration(ctx, p.Project, nil, "standalone", "ordinary task", 1, 0); err != nil {
		t.Fatal(err)
	}
	researchBrowser(t, ctx, s, `
 await until(()=>doc().querySelector("button"))
 document.querySelector("iframe").src="/tasks/"
 const rows=()=>[...doc().querySelectorAll("tbody tr")]
 await until(()=>doc().location.pathname==="/tasks/"&&rows().length===2)
 const tagged=rows().filter(r=>/连续研究|Continuous research/.test(r.innerText))
 if(tagged.length!==1||tagged[0].innerText.includes("ordinary task"))throw Error(doc().body.innerText)
 `)
}

func TestP15ReviewBrowser(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	_, _, exp, err := s.ContinueResearch(ctx, db.ResearchContinue{ProjectID: p.Project, SeriesID: p.Series, VersionID: p.Config.Version})
	if err != nil {
		t.Fatal(err)
	}
	prior, err := s.ResearchVersion(ctx, p.Project, p.Config.Version)
	if err != nil {
		t.Fatal(err)
	}
	next, val, err := s.SubmitResearch(ctx, p.Project, exp.ID, prior.Data)
	if err != nil || !val.OK {
		t.Fatal(err, val)
	}
	achieveRuntimeExploration(t, ctx, s, exp.ID)
	researchBrowser(t, ctx, s, `
 await until(()=>/已核实无变化|Verified unchanged/.test(doc().body.innerText))
 await click("验收本期成果","Accept this version")
 await click("将本期设为对比基准","Set as baseline")
 await click("基于本成果创建新的任务继续研究","Create a new task to continue research from this result")
 await until(()=>/保留全部对象|Keep all subjects/.test(doc().body.innerText))
 if(doc().querySelector('input[placeholder*=" ID"]'))throw Error("Unexpected ID field")
 await click("新建计划","New schedule")
 await until(()=>doc().querySelector("#period-version")?.options.length===2)
 `)
	series, err := s.ResearchSeries(ctx, p.Project, p.Series)
	if err != nil || series.BaselineVersionID == nil || *series.BaselineVersionID != next.ID {
		t.Fatal("new baseline not persisted", err)
	}
}

func TestP15ExistingImportsBrowser(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	_, _, e, err := s.CreateResearch(ctx, db.ResearchStart{ProjectID: p.Project, Title: "batch", Scope: db.ResearchScope{Products: []db.ResearchProductRef{{ID: "a", Name: "one"}}, Metrics: []db.ResearchMetricRef{{ID: "price", Name: "price"}}}, Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.ResearchVersion(ctx, p.Project, p.Config.Version)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.PublishDomainArtifact(ctx, p.Project, db.DomainArtifact{Name: "structured.md", Path: "structured.md", Task: v.ExplorationID}, []byte(v.Report)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"weekly.md", "code.zip", "job.py"} {
		if _, err = s.PublishDomainArtifact(ctx, p.Project, db.DomainArtifact{Name: name, Path: name}, []byte(name)); err != nil {
			t.Fatal(err)
		}
	}
	researchBrowser(t, ctx, s, `
 await until(()=>doc().querySelector("button"))
 document.querySelector("iframe").src="/tasks/?project=`+itoa(p.Project)+`&id=`+itoa(e.ID)+`&tab=files"
 const all=sel=>[...doc().querySelectorAll(sel)]
 const sources=()=>all("[name=selectArtifact]")
 const row=name=>all("article").find(x=>x.textContent.includes(name))
 const newTask=/基于本成果创建新的任务继续研究|Create a new task to continue research from this result/
 const pin=/引用此版本|Pin version/
 await until(()=>sources().length===2&&row("weekly.md"))
 sources()[0].closest("details").open=true
 if(all("article").some(a=>newTask.test(a.innerText)))throw Error("new research in task")
 if(pin.test(row("job.py").innerText)||/导入工作区|Import to workspace/.test(row("weekly.md").innerText)||row("weekly.md").querySelector("input[name=selectArtifact]"))throw Error("wrong type actions")
 const filter=async kind=>{
 const picker=doc().querySelector("[name=filterArtifactKind]")
 picker.value=kind
 picker.dispatchEvent(new Event("change",{bubbles:true}))
 }
 await filter("material")
 await until(()=>!row("job.py")&&row("weekly.md"))
 await click("引用此版本","Pin version")
 await until(()=>/已引用|Pinned/.test(row("weekly.md").innerText))
 if(/已导入|Imported/.test(row("weekly.md").innerText))throw Error("pin copied a file")
 await click("取消引用","Unpin version")
 await until(()=>pin.test(row("weekly.md").innerText))
 await filter("file")
 await until(()=>!row("weekly.md")&&sources().length===2)
 await click("新建文件","New File")
 await until(()=>doc().querySelector("[role=dialog] form input"))
 fill(doc().querySelector("[role=dialog] form input"),"notes.txt")
 await click("创建","Create")
 const editor=()=>doc().querySelector('textarea[rows="16"]')
 await until(editor)
 fill(editor(),"unsaved notes")
 sources()[0].click()
 await delay()
 sources()[1].click()
 await click("批量导入","Batch import")
 await until(()=>all("select[name=inheritArtifact]").length===2)
 const inherit=all("select[name=inheritArtifact]")[0]
 inherit.value="fixed"
 inherit.dispatchEvent(new Event("change",{bubbles:true}))
 await delay()
 all("input[name=dependArtifact]")[1].click()
 await until(()=>all("select[name=inheritArtifact]").length===1)
 await click("确认应用","Apply changes")
 await until(()=>!doc().querySelector("[role=dialog]")&&/后续继承|Inherit fixed/.test(row("job.py").innerText)&&/已导入|Imported/.test(row("code.zip").innerText))
 if(/已引用|Pinned|任务依赖|Task dependency/.test(row("code.zip").innerText)||sources().some(x=>x.checked))throw Error("unexpected dependency or stale selection")
 await until(()=>all("button,a,td,span").some(el=>!el.closest("article") && el.innerText.trim().endsWith("-code.zip")))
 if(editor()?.value!=="unsaved notes")throw Error("workspace draft lost")
 await click("保存","Save")
 await until(()=>/已保存|Saved/.test(doc().body.innerText))
 await click("发布到成果库","Publish to library")
 const kind=()=>doc().querySelector("select[name=artifactKind]")
 await until(kind)
 kind().value="file"
 kind().dispatchEvent(new Event("change",{bubbles:true}))
 await delay()
 await click("确认发布","Publish version")
 await until(()=>row("notes.txt")?.querySelector("input[name=selectArtifact]"))
 if(pin.test(row("notes.txt").innerText))throw Error("manual artifact kind ignored")
 document.querySelector("iframe").src="/artifacts/?project=`+itoa(p.Project)+`"
 await until(()=>doc().location.pathname==="/artifacts/"&&row("structured.md"))
 const resume=name=>[...row(name).querySelectorAll("button")].find(btn=>newTask.test(btn.innerText))
 if(resume("code.zip")||resume("job.py"))throw Error("unexpected creation from program")
 resume("weekly.md").click()
 await until(()=>/创建第一期任务|Create first period/.test(row("weekly.md").innerText))
 resume("structured.md").click()
 await until(()=>/创建下一期任务|Create next period/.test(row("structured.md").innerText))
 `)
	task, err := s.GetExploration(ctx, e.ID)
	if err != nil || task.Status != "paused" || task.Revision != e.Revision+1 || len(task.Dependencies) != 1 || !task.Dependencies[0].Inherit || task.Dependencies[0].SourcePath != "job.py" {
		t.Fatal(task, err)
	}
}

func TestP15WorkspacePickerBrowser(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	v, err := s.ResearchVersion(ctx, p.Project, p.Config.Version)
	if err != nil {
		t.Fatal(err)
	}
	done, err := s.GetExploration(ctx, *v.ExplorationID)
	if err != nil || done.Status != "achieved" {
		t.Fatal(err, done)
	}
	paused, err := s.CreateExplorationWithFiles(ctx, p.Project, nil, "", "reuse", 1, 0, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"guide.md", "workspace.zip", "job.py", "retired.csv"} {
		a, err := s.PublishDomainArtifact(ctx, p.Project, db.DomainArtifact{Name: name, Path: name}, []byte(name))
		if err != nil {
			t.Fatal(err)
		}
		if name == "retired.csv" {
			if err = s.WithdrawDomainArtifact(ctx, p.Project, a.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, task := range []*db.Exploration{paused, done} {
		t.Run(task.Status, func(t *testing.T) {
			researchBrowser(t, ctx, s, `
 await until(()=>doc().querySelector("button"))
 const frame=document.querySelector("iframe")
 frame.width="390"
 frame.src="/tasks/?project=`+itoa(p.Project)+`&id=`+itoa(task.ID)+`&tab=files"
 await until(()=>doc().location.pathname==="/tasks/")
 await click("从成果库导入","Import from library")
 const checks=()=>[...doc().querySelectorAll("input[name=pickWorkspaceArtifact]")]
 await until(()=>checks().length===2)
 const search=doc().querySelector('[role="dialog"] input:not([type=checkbox])')
 if(!checks().every(x=>/job.py|workspace.zip/.test(x.closest("label").innerText)))throw Error("wrong type")
 checks()[0].click()
 await delay()
 fill(search,"workspace")
 await until(()=>checks().length===1&&!checks()[0].checked)
 checks()[0].click()
 await click("下一步","Next")
 await until(()=>doc().querySelectorAll("[role=dialog] fieldset").length===2)
 const deps=[...doc().querySelectorAll("[name=dependArtifact]")]
 if(deps.length!==`+map[string]string{"achieved": "0", "paused": "2"}[task.Status]+`||deps.some(x=>x.checked)) throw Error("unexpected dependency options")
 await click("确认应用","Apply changes")
 await until(()=>!doc().querySelector("[role=dialog]"))
 const file=name=>[...doc().querySelectorAll("button")].find(x=>x.innerText.trim().endsWith("-"+name))
 await until(()=>file("workspace.zip")&&file("job.py"))
 file("job.py").click()
 await until(()=>doc().querySelector("textarea")?.value==="job.py")
 `)
			after, err := s.GetExploration(ctx, task.ID)
			want := task.Revision
			if task.Status == "paused" {
				want++
			}
			if err != nil || after.Status != task.Status || after.Revision != want || after.Summary != task.Summary || len(after.Dependencies) != 0 {
				t.Fatal(err, after)
			}
		})
	}
}

func TestP15WaitingBaselineBrowser(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	_, _, exp, err := s.CreateResearch(ctx, db.ResearchStart{ProjectID: p.Project, Title: "waiting", Scope: db.ResearchScope{Products: []db.ResearchProductRef{{ID: "p1", Name: "one"}}, Metrics: []db.ResearchMetricRef{{ID: "price", Name: "price"}}}, DraftTimezone: "UTC", Interval: &db.ResearchInterval{Unit: "hours", Every: 6}, EnableWhenReady: true})
	if err != nil {
		t.Fatal(err)
	}
	_, val, err := s.SubmitAgentResearch(ctx, p.Project, exp.ID, []byte(`{"products":[{"id":"p1","metrics":[{"id":"price"}]}]}`), 0)
	if err != nil || val.OK {
		t.Fatal(err, val)
	}
	if err = s.SetExplorationStatus(ctx, exp.ID, "cancelled", "cancelled"); err != nil {
		t.Fatal(err)
	}
	researchBrowser(t, ctx, s, `
 await until(()=>/等待对比基准|Waiting for baseline/.test(doc().body.innerText))
 const body=doc().body.innerText
 if(!/已取消|Cancelled/.test(body)||!/校验问题|validation issues/.test(body)||!body.includes("products[0].metrics[0].status")||!doc().querySelector('a[href*="/tasks/?project="][href*="&id="]'))throw Error(body)
 `)
	if _, err = s.RestartExploration(ctx, exp.ID); err != nil {
		t.Fatal(err)
	}
	prior, err := s.ResearchVersion(ctx, p.Project, p.Config.Version)
	if err != nil {
		t.Fatal(err)
	}
	_, val, err = s.SubmitAgentResearch(ctx, p.Project, exp.ID, prior.Data, 0)
	if err != nil || !val.OK {
		t.Fatal(err, val)
	}
	achieveRuntimeExploration(t, ctx, s, exp.ID)
	researchBrowser(t, ctx, s, `
 await until(()=>/等待对比基准|Waiting for baseline/.test(doc().body.innerText))
 await click("去核对第一期成果","Review first result")
 await click("验收本期成果","Accept this version")
 await click("将本期设为对比基准","Set as baseline")
 await until(()=>/未来三次|Next three/.test(doc().body.innerText)&&!/等待对比基准|Waiting for baseline/.test(doc().body.innerText))
 `)
	d, err := s.ResearchDashboard(ctx, p.Project, 0)
	if err != nil || len(d.Plans) != 1 || !d.Plans[0].Enabled || d.Plans[0].WaitingForBaseline || len(d.Fires) != 0 || len(d.Plans[0].Preview) != 3 {
		t.Fatal(err, d)
	}
}
