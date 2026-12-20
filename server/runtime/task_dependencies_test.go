package runtimeapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/sandbox"
)

func TestP15DependenciesHTTP(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	engine := execution.Engine{Store: s, DataDir: t.TempDir(), LLMLimiters: execution.NewLimiterCache()}
	live := NewLiveEngine(s, engine, nil)
	defer live.Shutdown()
	h := NewAegissHandler(engine, "test", nil, ResourceBindings{Live: live})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	digest := sha256.Sum256([]byte("test-session"))
	must(s.SaveSession(ctx, digest[:], time.Now().Add(time.Hour)))
	zip := bytes.Repeat([]byte{'P', 'K', 0, 0xff}, 420000)
	artifact, err := s.PublishDomainArtifact(ctx, p.Project, db.DomainArtifact{Name: "program", Path: "folder/analysis.zip"}, zip)
	must(err)
	ref, err := s.PublishDomainArtifact(ctx, p.Project, db.DomainArtifact{Name: "guide", Path: "README.md"}, []byte("guide"))
	must(err)
	request := func(path, ct string, body *bytes.Buffer, want int) []byte {
		t.Helper()
		r := httptest.NewRequest("POST", path, body)
		r.Header.Set("Content-Type", ct)
		r.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "test-session"})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s want %d got %d %s", path, want, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	deps := fmt.Sprintf(`[{"artifact_id":%d,"import":true},{"artifact_id":%d}]`, artifact.ID, ref.ID)
	task := fmt.Sprintf(`{"project_id":%d,"goal":"reuse","auto_start":false,"dependencies":%s}`, p.Project, deps)
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	must(writer.WriteField("task", task))
	file, err := writer.CreateFormFile("files", "extra.txt")
	must(err)
	_, err = file.Write([]byte("manual"))
	must(err)
	must(writer.Close())
	var exp db.Exploration
	must(json.Unmarshal(request("/api/v1/explorations", writer.FormDataContentType(), &form, 201), &exp))
	if exp.Status != "paused" || len(exp.Dependencies) != 2 || exp.Dependencies[1].WorkspacePath != "" {
		t.Fatal(exp)
	}
	root := filepath.Join(engine.DataDir, "explorations", itoa(exp.ID))
	entries, err := os.ReadDir(root)
	must(err)
	if len(entries) != 2 {
		t.Fatal(entries)
	}
	data, err := os.ReadFile(filepath.Join(root, exp.Dependencies[0].WorkspacePath))
	must(err)
	if !bytes.Equal(data, zip) {
		t.Fatal("raw bytes changed")
	}
	prompt, err := execution.AssembleSessionTools(ctx, execution.AssemblyConfig{Store: s, ProjectID: p.Project, TaskID: exp.ID, AgentRole: "planner", WorkDir: root, DataDir: engine.DataDir})
	must(err)
	defer prompt.Cleanup()
	if !bytes.Contains([]byte(prompt.DomainContext), []byte(exp.Dependencies[0].WorkspacePath)) {
		t.Fatal("missing dependency context")
	}

	// A bad timezone fails after staging and installing. No files may survive.
	researchPath := "/api/v1/projects/" + itoa(p.Project) + "/research"
	research := fmt.Sprintf(`{"brief":{"title":"check","subjects":["one"],"metrics":["price"],"interval":{"unit":"hours","every":3}},"dependencies":%s,"draft_timezone":"bad/timezone","auto_start":false}`, deps)
	request(researchPath, "application/json", bytes.NewBufferString(research), 422)
	missing := filepath.Join(engine.DataDir, "explorations", itoa(exp.ID+1), exp.Dependencies[0].WorkspacePath)
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("left dependency after rollback", err)
	}
	// The task workspace may already have data. It must never be overwritten.
	existing := filepath.Join(engine.DataDir, "explorations", itoa(exp.ID+2), exp.Dependencies[0].WorkspacePath)
	must(os.MkdirAll(filepath.Dir(existing), 0755))
	must(os.WriteFile(existing, []byte("keep"), 0600))
	request("/api/v1/explorations", "application/json", bytes.NewBufferString(task), 409)
	data, err = os.ReadFile(existing)
	must(err)
	if string(data) != "keep" {
		t.Fatal("file overwritten")
	}
	must(s.WithdrawDomainArtifact(ctx, p.Project, artifact.ID))
	request("/api/v1/explorations", "application/json", bytes.NewBufferString(task), 409)
	tasks, err := s.ListExplorations(ctx, p.Project)
	must(err)
	if len(tasks) != 2 {
		t.Fatal("partial tasks", len(tasks))
	}
}

func TestP15DependencySandbox(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	sb, err := sandbox.New(sandbox.Config{Mode: sandbox.ModeDocker, DataDir: root, DockerHost: "unix://" + filepath.Join(root, "unused.sock")})
	must(err)
	engine := execution.Engine{Store: s, DataDir: root, Sandbox: sb, LLMLimiters: execution.NewLimiterCache()}
	live := NewLiveEngine(s, engine, nil)
	defer live.Shutdown()
	api := &aegissAPI{engine: engine, dataDir: root}
	body := []byte{'P', 'K', 0, 0xff, 11}
	art, err := s.PublishDomainArtifact(ctx, p.Project, db.DomainArtifact{Name: "bundle", Path: "code.zip"}, body)
	must(err)
	b := api.taskInputs(ctx, nil)
	series, _, exp, err := s.CreateResearch(ctx, db.ResearchStart{
		ProjectID: p.Project, Title: "reuse", Scope: db.ResearchScope{Products: []db.ResearchProductRef{{ID: "p1", Name: "one"}}, Metrics: []db.ResearchMetricRef{{ID: "price", Name: "price"}}},
		Dependencies: []db.DependencyChoice{{ArtifactID: art.ID, Import: true, Inherit: true}}, Inputs: &b.TaskFileBatch,
	})
	b.finish(err == nil)
	must(err)
	filename := exp.Dependencies[0].WorkspacePath
	first := filepath.Join(root, "tasks", itoa(exp.ID), filename)
	data, err := os.ReadFile(first)
	must(err)
	if !bytes.Equal(data, body) {
		t.Fatal("first bytes")
	}
	// Prior local edits must never propagate to recurring tasks.
	must(os.WriteFile(first, []byte("unpublished local change"), 0600))
	v, validation, err := s.SubmitResearch(ctx, p.Project, exp.ID, []byte(`{"schema_version":1,"template":"competitor_tracking_v1","collected_at":"2026-02-02T00:00:00Z","products":[{"id":"p1","name":"one","metrics":[{"id":"price","name":"price","status":"not_applicable","reason":"not offered","source":{"id":"site","collected_at":"2026-02-02T00:00:00Z"}}]}]}`))
	must(err)
	if !validation.OK {
		t.Fatal(validation)
	}
	achieveRuntimeExploration(t, ctx, s, exp.ID)
	_, err = s.AcceptResearchVersion(ctx, p.Project, v.ID)
	must(err)
	_, err = s.ConfirmResearchBaseline(ctx, p.Project, series.ID, v.ID, nil, "operator", "")
	must(err)
	p.Series = series.ID
	p.Config.Version = v.ID
	now := time.Now()
	p, err = s.SaveResearchPlan(ctx, p, now)
	must(err)
	p, err = s.SwitchResearchPlan(ctx, p.Project, p.ID, p.Revision, true, now)
	must(err)
	fire, err := live.dispatchResearch(ctx, p.Project, p.ID, 0, "", p.Next)
	must(err)
	if fire.Task == 0 || fire.Task == exp.ID {
		t.Fatal(fire)
	}
	dir := filepath.Join(root, "tasks", itoa(fire.Task))
	data, err = os.ReadFile(filepath.Join(dir, filename))
	must(err)
	if !bytes.Equal(data, body) {
		t.Fatal("scheduled bytes")
	}
	if img := os.Getenv("AEGISS_TEST_DEPS_IMAGE"); img != "" {
		// Optional local smoke check with a read-only bind of only this test's inputs.
		run, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(run, "docker", "run", "--rm", "--pull=never", "--network=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--volume", dir+":/workspace:ro", "--entrypoint", "/bin/cat", img, "/workspace/"+filename).CombinedOutput()
		if err != nil || !bytes.Equal(out, body) {
			t.Fatalf("container import %v %q", err, out)
		}
	}
}

func TestP15ExistingTaskImportsHTTP(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	engine := execution.Engine{Store: s, DataDir: t.TempDir(), LLMLimiters: execution.NewLimiterCache()}
	live := NewLiveEngine(s, engine, nil)
	defer live.Shutdown()
	h := NewAegissHandler(engine, "test", nil, ResourceBindings{Live: live})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	digest := sha256.Sum256([]byte("test-session"))
	must(s.SaveSession(ctx, digest[:], time.Now().Add(time.Hour)))
	e, err := s.CreateExplorationWithFiles(ctx, p.Project, nil, "", "target", 1, 0, true, nil)
	must(err)
	publish := func(project int64, name string) db.DomainArtifact {
		a, err := s.PublishDomainArtifact(ctx, project, db.DomainArtifact{Name: name, Path: "src/" + name}, []byte(name))
		must(err)
		return a
	}
	a, b, c := publish(p.Project, "a.zip"), publish(p.Project, "b.md"), publish(p.Project, "c.csv")
	other, err := s.CreateProject(ctx, "other", "other")
	must(err)
	foreign := publish(other.ID, "foreign")
	root := filepath.Join(engine.DataDir, "explorations", itoa(e.ID))
	local := func(a db.DomainArtifact) string { return filepath.Join(root, fmt.Sprintf("dep-%d-%s", a.ID, a.Name)) }
	request := func(method, path string, body any, want int) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		must(err)
		r := httptest.NewRequest(method, path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "test-session"})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s want %d got %d %s", path, want, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	catalog := func() map[int64]db.DomainArtifact {
		var list struct{ Items []db.DomainArtifact }
		must(json.Unmarshal(request("GET", fmt.Sprintf("/api/v1/projects/%d/artifacts?task=%d", p.Project, e.ID), nil, 200), &list))
		items := map[int64]db.DomainArtifact{}
		for _, a := range list.Items {
			items[a.ID] = a
		}
		return items
	}
	post := func(want int, revision int64, items ...db.ArtifactChange) []byte {
		t.Helper()
		return request("POST", fmt.Sprintf("/api/v1/explorations/%d/artifacts/import", e.ID), map[string]any{"revision": revision, "items": items}, want)
	}
	change := func(id int64, copy, dep bool) db.ArtifactChange {
		return db.ArtifactChange{DependencyChoice: db.DependencyChoice{ArtifactID: id, Import: copy}, Dependency: dep}
	}
	rev := e.Revision
	copyOnly, depOnly, both := change(a.ID, true, false), change(b.ID, false, true), change(c.ID, true, true)
	refPath := func(id int64) string { return fmt.Sprintf("/api/v1/projects/%d/artifacts/%d/reference", p.Project, id) }
	pin := map[string]any{"task": e.ID}
	unpin := func(id int64, remove bool, revision int64, want int) {
		t.Helper()
		request("DELETE", refPath(id), map[string]any{"task": e.ID, "revision": revision, "remove_dependency": remove}, want)
	}
	if a.Kind != db.ArtifactFile || b.Kind != db.ArtifactMaterial || c.Kind != db.ArtifactFile {
		t.Fatal(a, b, c)
	}
	request("POST", refPath(a.ID), pin, 422)
	post(422, rev, change(a.ID, false, true))
	post(422, rev, copyOnly, change(b.ID, true, true))
	request("POST", refPath(b.ID), pin, 200)
	if catalog()[b.ID].Referenced == nil {
		t.Fatal("pin missing")
	}
	unpin(foreign.ID, false, rev, 409)
	unpin(b.ID, false, rev+1, 409)
	if catalog()[b.ID].Referenced == nil {
		t.Fatal("stale unpin")
	}
	unpin(b.ID, false, rev, 200)
	unpin(b.ID, false, rev, 200)
	receipt, _, err := s.ReadDomainChunk(ctx, p.Project, e.ID, b.ID, false, 0, 4096)
	must(err)
	if receipt.Referenced != nil || catalog()[b.ID].Referenced != nil {
		t.Fatal("agent restored pin")
	}
	rawPins, err := s.DomainPins(ctx, p.Project, e.ID)
	must(err)
	if len(rawPins) > 0 {
		t.Fatal("stale agent context", string(rawPins))
	}
	request("POST", refPath(b.ID), pin, 200)
	if catalog()[b.ID].Referenced == nil {
		t.Fatal("cannot pin again")
	}
	unpin(b.ID, false, rev, 200)
	invalid := both
	invalid.Inherit = true
	post(422, rev, invalid)
	post(422, rev, change(a.ID, false, false))
	post(422, rev, copyOnly, copyOnly)
	post(409, rev, copyOnly, change(foreign.ID, true, true))
	post(409, rev+1, both)
	must(os.MkdirAll(root, 0755))
	must(os.WriteFile(local(c), []byte("original"), 0600))
	post(409, rev, copyOnly, depOnly, both)
	check, err := s.GetExploration(ctx, e.ID)
	must(err)
	if check.Revision != rev || len(check.Dependencies) != 0 || catalog()[b.ID].Referenced != nil {
		t.Fatal("partial edit", check)
	}
	if _, err = os.Stat(local(a)); !os.IsNotExist(err) {
		t.Fatal("partial file", err)
	}
	data, err := os.ReadFile(local(c))
	must(err)
	if string(data) != "original" {
		t.Fatal("overwritten")
	}
	must(os.Remove(local(c)))
	post(200, rev, copyOnly, depOnly, both)
	rev++
	post(409, rev-1, both)
	check, err = s.GetExploration(ctx, e.ID)
	must(err)
	if check.Revision != rev || len(check.Dependencies) != 2 || check.Status != "paused" {
		t.Fatal(check)
	}
	items := catalog()
	if items[a.ID].ImportedPath != filepath.Base(local(a)) || items[a.ID].ImportMissing || items[a.ID].Referenced != nil || items[b.ID].ImportedPath != "" || items[b.ID].Referenced == nil || items[c.ID].Referenced != nil || items[c.ID].ImportedPath == "" {
		t.Fatal(items)
	}
	files, err := s.ExplorationGraph(e.ID).RecentFiles(ctx)
	must(err)
	if len(files) != 2 || files[0].ArtifactID != a.ID || files[0].Digest != a.Digest {
		t.Fatal(files)
	}
	must(os.WriteFile(local(a), []byte("local edits"), 0600))
	raw := post(200, rev, copyOnly, depOnly, both)
	var result struct {
		Changed  bool
		Revision int64
	}
	must(json.Unmarshal(raw, &result))
	if result.Changed || result.Revision != rev {
		t.Fatal("duplicate revised task", result)
	}
	post(200, rev, change(a.ID, true, true))
	rev++
	data, err = os.ReadFile(local(a))
	must(err)
	if string(data) != "local edits" {
		t.Fatal("lost local changes")
	}
	must(os.Remove(local(a)))
	if !catalog()[a.ID].ImportMissing {
		t.Fatal("stale file status")
	}
	post(200, rev, copyOnly)
	rev++
	data, err = os.ReadFile(local(a))
	must(err)
	if string(data) != a.Name || catalog()[a.ID].ImportMissing {
		t.Fatal("missing copy not restored")
	}
	check, err = s.GetExploration(ctx, e.ID)
	must(err)
	if len(check.Dependencies) != 3 || check.Revision != rev {
		t.Fatal("lost unrelated dependencies", check)
	}
	worker, err := execution.AssembleSessionTools(ctx, execution.AssemblyConfig{Store: s, ProjectID: p.Project, TaskID: e.ID, AgentRole: "worker", WorkDir: root, DataDir: engine.DataDir})
	must(err)
	defer worker.Cleanup()
	if !bytes.Contains([]byte(worker.DomainContext), []byte(filepath.Base(local(a)))) || !bytes.Contains([]byte(worker.DomainContext), []byte(b.Digest)) {
		t.Fatal("worker missing imported or reference-only inputs")
	}

	// Two tabs start from the same revision. Only the winning request can write
	// its file, update the manifest and advance the task.
	race := []db.DomainArtifact{publish(p.Project, "one.csv"), publish(p.Project, "two.csv")}
	codes := make(chan int, 2)
	start := make(chan struct{})
	for _, artifact := range race {
		body, err := json.Marshal(map[string]any{"revision": rev, "items": []db.ArtifactChange{change(artifact.ID, true, true)}})
		must(err)
		r := httptest.NewRequest("POST", fmt.Sprintf("/api/v1/explorations/%d/artifacts/import", e.ID), bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "test-session"})
		go func() {
			<-start
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			codes <- w.Code
		}()
	}
	close(start)
	first, second := <-codes, <-codes
	if !(first == 200 && second == 409 || first == 409 && second == 200) {
		t.Fatal(first, second)
	}
	rev++
	items = catalog()
	copied := 0
	for _, artifact := range race {
		_, err = os.Stat(local(artifact))
		if err == nil {
			copied++
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if (items[artifact.ID].ImportedPath != "") != (err == nil) || items[artifact.ID].Referenced != nil {
			t.Fatal("partial import or unexpected pin")
		}
	}
	check, err = s.GetExploration(ctx, e.ID)
	must(err)
	if copied != 1 || check.Revision != rev || len(check.Dependencies) != 4 {
		t.Fatal(check, copied)
	}
	unpin(b.ID, false, rev, 409)
	if catalog()[b.ID].Referenced == nil {
		t.Fatal("removed an active dependency without confirmation")
	}
	must(s.WithdrawDomainArtifact(ctx, p.Project, b.ID))
	unpin(b.ID, true, rev, 200)
	rev++
	unpin(a.ID, true, rev, 200)
	rev++
	check, err = s.GetExploration(ctx, e.ID)
	must(err)
	if len(check.Dependencies) != 2 || check.Status != "paused" || check.Revision != rev || catalog()[b.ID].Referenced != nil || catalog()[a.ID].ImportedPath == "" {
		t.Fatal(check)
	}
	if _, err = os.Stat(local(a)); err != nil {
		t.Fatal("unpin deleted copy", err)
	}
	post(409, rev, depOnly)
	must(s.SetExplorationStatus(ctx, e.ID, "cancelled", "done"))
	post(409, rev, both)
	closedFile := publish(p.Project, "after.py")
	late := change(closedFile.ID, true, false)
	request("POST", fmt.Sprintf("/api/v1/explorations/%d/artifacts/import", e.ID), map[string]any{"revision": rev, "status": "paused", "items": []db.ArtifactChange{late}}, 409)
	post(409, rev, late, both)
	post(409, rev, change(b.ID, true, false)) // withdrawn versions are checked before type validation
	if _, err = os.Stat(local(closedFile)); !os.IsNotExist(err) {
		t.Fatal("partial import after closing", err)
	}
	raw = post(200, rev, late)
	must(json.Unmarshal(raw, &result))
	if !result.Changed || result.Revision != rev {
		t.Fatal(result)
	}
	raw = post(200, rev, late)
	must(json.Unmarshal(raw, &result))
	if result.Changed {
		t.Fatal("duplicate copy", result)
	}
	after, err := s.GetExploration(ctx, e.ID)
	must(err)
	if after.Status != "cancelled" || after.Revision != rev || after.Summary != "done" || len(after.Dependencies) != len(check.Dependencies) {
		t.Fatal(after)
	}
	data, err = os.ReadFile(local(closedFile))
	must(err)
	if string(data) != closedFile.Name || catalog()[closedFile.ID].ImportedPath == "" {
		t.Fatal("missing copy")
	}
	retired := publish(p.Project, "retired.py")
	must(s.WithdrawDomainArtifact(ctx, p.Project, retired.ID))
	var active struct{ Items []db.DomainArtifact }
	must(json.Unmarshal(request("GET", fmt.Sprintf("/api/v1/projects/%d/artifacts?task=%d&kind=file&active_only=true&q=.py", p.Project, e.ID), nil, 200), &active))
	if len(active.Items) != 1 || active.Items[0].ID != closedFile.ID || active.Items[0].ImportedPath != filepath.Base(local(closedFile)) {
		t.Fatal(active)
	}
}
