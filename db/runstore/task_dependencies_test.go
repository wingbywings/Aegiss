package runstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestP15DependencyInheritance(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	source, err := s.CreateExploration(ctx, project, nil, "", "source", 1, 0)
	requireP0(t, err)
	publish := func(name, body string, producer *int64) DomainArtifact {
		a, err := s.PublishDomainArtifact(ctx, project, DomainArtifact{Name: name, Task: producer, Path: "folder/" + name}, []byte(body))
		requireP0(t, err)
		return a
	}
	fixed := publish("code.zip", "code v1", &source.ID)
	follow := publish("inputs.csv", "data v1", &source.ID)
	once := publish("note.md", "not inherited", nil)
	files := map[string]string{}
	installs := 0
	batch := func() *TaskFileBatch {
		return &TaskFileBatch{Stage: func(name string, data []byte) error { files[name] = string(data); return nil }, Install: func(id int64) error { installs++; return nil }}
	}
	start := ResearchStart{ProjectID: project, Title: "test", Scope: m2Scope(1), RequestKey: "once", Inputs: batch(), Dependencies: []DependencyChoice{
		{ArtifactID: fixed.ID, Import: true, Inherit: true},
		{ArtifactID: follow.ID, Import: true, Inherit: true, Latest: true},
		{ArtifactID: once.ID},
	}}
	series, _, e, err := s.CreateResearch(ctx, start)
	requireP0(t, err)
	_, _, again, err := s.CreateResearch(ctx, start)
	requireP0(t, err)
	if len(e.Dependencies) != 3 || len(files) != 2 || again.ID != e.ID || installs != 1 {
		t.Fatal(e, files)
	}
	changed := start
	changed.Dependencies = start.Dependencies[:1]
	if _, _, _, err = s.CreateResearch(ctx, changed); !errors.Is(err, ErrResearchConflict) {
		t.Fatal("changed replay", err)
	}
	receipts := m2Receipts(t, ctx, s, e, []string{"https://example.org/p1"})
	v := m2SubmitAccept(t, ctx, s, project, e, m2Snapshot(1, 1, receipts, nil))
	_, err = s.ConfirmResearchBaseline(ctx, project, series.ID, v.ID, nil, "operator", "test")
	requireP0(t, err)
	publish("code.zip", "code v2", &source.ID)
	next := publish("inputs.csv", "data v2", &source.ID)
	publish("inputs.csv", "wrong publisher", nil)
	in := ResearchContinue{VersionID: v.ID, ProjectID: project, SeriesID: series.ID, Inputs: batch()}
	preview, err := s.ContinuePreview(ctx, project, in)
	requireP0(t, err)
	check := func(deps []TaskDependency) {
		t.Helper()
		if len(deps) != 2 || deps[0].ArtifactID != fixed.ID || deps[1].ArtifactID != next.ID || deps[1].Digest != next.Digest || deps[1].Version != 2 {
			t.Fatal(deps)
		}
	}
	check(preview.Dependencies)
	if installs != 1 {
		t.Fatal("preview installed files")
	}
	files = map[string]string{}
	_, period, e2, err := s.ContinueResearch(ctx, in)
	requireP0(t, err)
	check(e2.Dependencies)
	var frozen FrozenResearchInput
	requireP0(t, json.Unmarshal(period.FrozenInput, &frozen))
	check(frozen.Dependencies)
	if files[frozen.Dependencies[0].WorkspacePath] != "code v1" || files[frozen.Dependencies[1].WorkspacePath] != "data v2" {
		t.Fatal(files)
	}
	now := time.Now()
	plan, err := s.SaveResearchPlan(ctx, ResearchPlan{Project: project, Series: series.ID, Config: m3Config()}, now)
	requireP0(t, err)
	plan, err = s.SwitchResearchPlan(ctx, project, plan.ID, plan.Revision, true, now)
	requireP0(t, err)
	f, err := s.DispatchResearchWithInputs(ctx, project, plan.ID, 0, "", plan.Next, batch())
	requireP0(t, err)
	started, err := s.GetExploration(ctx, f.Task)
	requireP0(t, err)
	check(started.Dependencies)
	if installs != 3 {
		t.Fatal(installs)
	}
	requireP0(t, s.SetExplorationStatus(ctx, f.Task, "cancelled", "done"))
	broken := batch()
	broken.Install = func(int64) error { return errors.New("simulated import conflict") }
	failed, err := s.DispatchResearchWithInputs(ctx, project, plan.ID, plan.Revision, "failed-import", plan.Next, broken)
	requireP0(t, err)
	if failed.State != "skipped" || failed.Task != 0 || failed.Reason != "dependency_import_failed" {
		t.Fatal(failed)
	}
	periods, err := s.ResearchPeriods(ctx, project, series.ID)
	requireP0(t, err)
	if len(periods) != 3 {
		t.Fatal("left a partial period", len(periods))
	}
	requireP0(t, s.WithdrawDomainArtifact(ctx, project, fixed.ID))
	if _, _, _, err = s.ContinueResearch(ctx, in); !errors.Is(err, ErrDependencyUnavailable) {
		t.Fatal("withdrawn pinned version", err)
	}
	fire, err := s.DispatchResearchWithInputs(ctx, project, plan.ID, 0, "", plan.Preview[1], batch())
	requireP0(t, err)
	if fire.State != "skipped" || fire.Reason != "dependency_unavailable" || fire.Task != 0 || installs != 3 {
		t.Fatal(fire)
	}
	dashboard, err := s.ResearchDashboard(ctx, project, 0)
	requireP0(t, err)
	if len(dashboard.Inbox) == 0 {
		t.Fatal("missing dependency notice")
	}
}

func TestP15DependencyIsolation(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	other, err := s.CreateProject(ctx, "other", "other")
	requireP0(t, err)
	a, err := s.PublishDomainArtifact(ctx, project, DomainArtifact{Name: "code", Path: "../../a.zip"}, []byte("bytes"))
	requireP0(t, err)
	create := func(p int64, deps ...DependencyChoice) error {
		_, err := s.CreateExplorationWithFiles(ctx, p, nil, "", "new", 1, 0, true, &TaskFileBatch{Dependencies: deps})
		return err
	}
	d := DependencyChoice{ArtifactID: a.ID, Import: true}
	if err = create(other.ID, d); !errors.Is(err, ErrDependencyUnavailable) {
		t.Fatal(err)
	}
	if err = create(project, d, d); !errors.Is(err, ErrDependencyInvalid) {
		t.Fatal(err)
	}
	if err = create(project, make([]DependencyChoice, 17)...); !errors.Is(err, ErrDependencyInvalid) {
		t.Fatal(err)
	}
	if err = create(project, DependencyChoice{ArtifactID: a.ID, Latest: true}); !errors.Is(err, ErrDependencyInvalid) {
		t.Fatal(err)
	}
	list, err := s.ListExplorations(ctx, project)
	requireP0(t, err)
	if len(list) != 0 {
		t.Fatal("partial task", list)
	}
	e, err := s.CreateExploration(ctx, project, nil, "", "new", 1, 0)
	requireP0(t, err)
	tx, err := s.pool.BeginTx(ctx, nil)
	requireP0(t, err)
	defer tx.Rollback()
	deps, err := resolveDependencies(ctx, tx, project, []DependencyChoice{d}, false)
	requireP0(t, err)
	deps[0].Digest = "invalid"
	err = installTaskInputs(ctx, tx, e, deps, &TaskFileBatch{Stage: func(string, []byte) error { t.Fatal("corrupt data staged"); return nil }, Install: func(int64) error { return nil }})
	if !errors.Is(err, ErrDependencyUnavailable) {
		t.Fatal(err)
	}
	for _, name := range []string{"../a.zip", "a\\b.txt", "../../.env", strings.Repeat("长", 120) + ".zip"} {
		dst := dependencyFilename(TaskDependency{SourcePath: name, DependencyChoice: d})
		if !strings.HasPrefix(dst, fmt.Sprintf("dep-%d-", a.ID)) || strings.ContainsAny(dst, "/\\") || len(dst) > 255 {
			t.Fatal(dst)
		}
	}
}

func TestP15DependencyUpgrade(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	requireP0(t, s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "previous", "previous")
	requireP0(t, err)
	e, err := s.CreateExploration(ctx, p.ID, nil, "", "legacy", 1, 0)
	requireP0(t, err)
	s.Close()
	_, err = pool.ExecContext(ctx, `BEGIN;
 ALTER TABLE public.explorations DROP COLUMN dependencies;
 DELETE FROM public.schema_migrations WHERE version>=72;
 COMMIT;`)
	requireP0(t, err)
	s, err = OpenAegiss(ctx, dsn)
	requireP0(t, err)
	defer s.Close()
	after, err := s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if after == nil || len(after.Dependencies) != 0 || after.Goal != e.Goal || after.Status != e.Status {
		t.Fatal(after)
	}
}

func TestP15ExistingDependencies(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	series, period, e, err := s.CreateResearch(ctx, ResearchStart{ProjectID: p, Title: "edits", Scope: m2Scope(1)})
	requireP0(t, err)
	publish := func(name, body string) DomainArtifact {
		a, err := s.PublishDomainArtifact(ctx, p, DomainArtifact{Name: name, Path: name}, []byte(body))
		requireP0(t, err)
		return a
	}
	code := publish("job.zip", "v1")
	guide := publish("notes.md", "data")
	var staged []string
	batch := func() *TaskFileBatch {
		return &TaskFileBatch{Stage: func(name string, b []byte) error { staged = append(staged, string(b)); return nil }, Install: func(int64) error { return nil }}
	}
	changes := []ArtifactChange{
		{Dependency: true, DependencyChoice: DependencyChoice{ArtifactID: code.ID, Import: true, Inherit: true, Latest: true}},
		{Dependency: true, DependencyChoice: DependencyChoice{ArtifactID: guide.ID}},
	}
	graph := s.ExplorationGraph(e.ID)
	_, running := p0Claim(t, ctx, graph)
	edit, err := s.ReviseExploration(ctx, e.ID, ExplorationEdit{Expected: e.Revision, Files: batch(), Artifacts: changes})
	requireP0(t, err)
	if !edit.Replaced || edit.Task.Revision != e.Revision+1 || len(edit.Task.Dependencies) != 2 || len(staged) != 1 {
		t.Fatal(edit.Task, staged)
	}
	stale := WithExecution(ctx, running.Revision, running.AttemptID)
	if _, err = graph.RecordWorkerFact(stale, running.ID, "work#1", map[string]any{"evidence": "outdated"}); err == nil {
		t.Fatal("accepted late evidence")
	}
	var archived bool
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT inputs->'dependencies'='[]'::jsonb AND inputs->'artifact_imports'='{}'::jsonb FROM public.exploration_revisions WHERE exploration_id=$1 AND revision=$2`, e.ID, e.Revision).Scan(&archived))
	if !archived {
		t.Fatal("previous inputs overwritten")
	}
	after, err := s.ResearchPeriodByTask(ctx, p, e.ID)
	requireP0(t, err)
	if after.FrozenDigest != period.FrozenDigest || len(after.CurrentDependencies) != 2 {
		t.Fatal(after)
	}
	receipts := m2Receipts(t, ctx, s, edit.Task, []string{"https://example.org/p1"})
	v := m2SubmitAccept(t, ctx, s, p, edit.Task, m2Snapshot(1, 1, receipts, nil))
	_, err = s.ConfirmResearchBaseline(ctx, p, series.ID, v.ID, nil, "tester", "baseline")
	requireP0(t, err)
	next := publish("job.zip", "v2")
	// Simulate later edits to the task. Its published version must keep the original choices.
	_, err = s.pool.ExecContext(ctx, `UPDATE public.explorations SET dependencies='[]' WHERE id=$1`, e.ID)
	requireP0(t, err)
	in := ResearchContinue{ProjectID: p, VersionID: v.ID, Inputs: batch()}
	preview, err := s.ContinuePreview(ctx, p, in)
	requireP0(t, err)
	if len(preview.Dependencies) != 1 || preview.Dependencies[0].ArtifactID != next.ID || len(staged) != 1 {
		t.Fatal(preview.Dependencies)
	}
	_, _, child, err := s.ContinueResearch(ctx, in)
	requireP0(t, err)
	if len(child.Dependencies) != 1 || child.Dependencies[0].ArtifactID != next.ID || len(staged) != 2 || staged[1] != "v2" {
		t.Fatal(child, staged)
	}
	now := time.Now()
	plan, err := s.SaveResearchPlan(ctx, ResearchPlan{Project: p, Series: series.ID, Config: m3Config()}, now)
	requireP0(t, err)
	plan, err = s.SwitchResearchPlan(ctx, p, plan.ID, plan.Revision, true, now)
	requireP0(t, err)
	fire, err := s.DispatchResearchWithInputs(ctx, p, plan.ID, 0, "", plan.Next, batch())
	requireP0(t, err)
	if fire.Task == 0 || len(staged) != 3 || staged[2] != "v2" {
		t.Fatal(fire, staged)
	}
}

func TestP15ArtifactResearch(t *testing.T) {
	ctx, s, plan, id, _ := m3Plan(t, m3Config())
	p := plan.Project
	v, err := s.ResearchVersion(ctx, p, id)
	requireP0(t, err)
	publish := func(name, body string) int64 {
		a, err := s.PublishDomainArtifact(ctx, p, DomainArtifact{Task: v.ExplorationID, Name: name, Path: name}, []byte(body))
		requireP0(t, err)
		return a.ID
	}
	report := publish("report.md", v.Report)
	snapshot := publish("result.json", string(v.Data))
	ordinary := publish("weekly.md", "independent")
	zip := publish("code.zip", v.Report)
	readme := publish("00_README.md", "how to run")
	script := publish("main.py", "print(1)")
	items, err := s.DomainArtifacts(ctx, p, 0, "", true, 0)
	requireP0(t, err)
	if len(items) != 6 {
		t.Fatal(items)
	}
	for _, a := range items {
		in := ResearchContinue{ProjectID: p, ExplorationID: *v.ExplorationID, ArtifactID: a.ID}
		preview, err := s.ContinuePreview(ctx, p, in)
		switch a.ID {
		case report, snapshot:
			requireP0(t, err)
			if a.ResearchVersionID != v.ID || a.ResearchReport || preview.SourceVersionID != v.ID || preview.SourceArtifactID != a.ID {
				t.Fatal(a, preview)
			}
		case ordinary:
			requireP0(t, err)
			if !a.ResearchReport || preview.SourceVersionID != 0 || preview.LegacyNote == "" || len(preview.Dependencies) != 1 {
				t.Fatal(a, preview)
			}
			in.AddProducts = m2Scope(1).Products
			in.MetricChanges = m2Scope(1).Metrics
			series, period, e, err := s.ContinueResearch(ctx, in)
			requireP0(t, err)
			if series.ID == v.SeriesID || period.PeriodNo != 1 || len(e.Dependencies) != 1 || e.Dependencies[0].Import {
				t.Fatal(e)
			}
		case zip, readme, script:
			if !errors.Is(err, ErrResearch) || a.ResearchReport || a.ResearchVersionID != 0 {
				t.Fatal(a, err)
			}
		}
	}
	if _, err = s.ContinuePreview(ctx, p, ResearchContinue{ProjectID: p, ArtifactID: ordinary, VersionID: id}); !errors.Is(err, ErrResearch) {
		t.Fatal(err)
	}
	requireP0(t, s.WithdrawDomainArtifact(ctx, p, report))
	if _, err = s.ContinuePreview(ctx, p, ResearchContinue{ProjectID: p, ArtifactID: report, VersionID: id}); !errors.Is(err, ErrResearchWithdrawn) {
		t.Fatal(err)
	}
}

func TestP15ExistingImportUpgrade(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	requireP0(t, s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "old", "old")
	requireP0(t, err)
	a, err := s.PublishDomainArtifact(ctx, p.ID, DomainArtifact{Name: "file", Path: "file.csv"}, []byte("a"))
	requireP0(t, err)
	b, err := s.PublishDomainArtifact(ctx, p.ID, DomainArtifact{Name: "ref", Path: "ref.md"}, []byte("b"))
	requireP0(t, err)
	_, _, e, err := s.CreateResearch(ctx, ResearchStart{ProjectID: p.ID, Title: "pre-upgrade", Scope: m2Scope(1),
		Dependencies: []DependencyChoice{{ArtifactID: a.ID, Import: true, Inherit: true}, {ArtifactID: b.ID}},
		Inputs:       &TaskFileBatch{Stage: func(string, []byte) error { return nil }, Install: func(int64) error { return nil }}})
	requireP0(t, err)
	receipts := m2Receipts(t, ctx, s, e, []string{"https://example.org/p1"})
	v := m2SubmitAccept(t, ctx, s, p.ID, e, m2Snapshot(1, 1, receipts, nil))
	s.Close()
	_, err = pool.ExecContext(ctx, `BEGIN;
 ALTER TABLE public.domain_artifacts DROP COLUMN kind;
 ALTER TABLE public.domain_references DROP COLUMN unpinned_at;
 ALTER TABLE public.explorations DROP COLUMN artifact_imports;
 ALTER TABLE public.research_versions DROP COLUMN input_dependencies;
 DELETE FROM public.schema_migrations WHERE version>=73;
 COMMIT;`)
	requireP0(t, err)
	s, err = OpenAegiss(ctx, dsn)
	requireP0(t, err)
	defer s.Close()
	items, err := s.DomainArtifacts(ctx, p.ID, e.ID, "", true, 0)
	requireP0(t, err)
	if len(items) != 2 || items[0].Kind != ArtifactMaterial || items[1].Kind != ArtifactFile || items[0].Referenced == nil || items[0].ImportedPath != "" || items[1].ImportedPath != e.Dependencies[0].WorkspacePath {
		t.Fatal(items)
	}
	preview, err := s.ContinuePreview(ctx, p.ID, ResearchContinue{ProjectID: p.ID, VersionID: v.ID})
	requireP0(t, err)
	if len(preview.Dependencies) != 1 || preview.Dependencies[0].ArtifactID != a.ID {
		t.Fatal(preview)
	}
}

func TestP15ArtifactKinds(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	publish := func(name, path, kind, want string) DomainArtifact {
		t.Helper()
		item, err := s.PublishDomainArtifact(ctx, p, DomainArtifact{Name: name, Path: path, Kind: kind}, []byte("sample"))
		requireP0(t, err)
		if item.Kind != want {
			t.Fatalf("%s: %q", path, item.Kind)
		}
		return item
	}
	first := publish("tools", "src/README.MD", "", ArtifactMaterial)
	latest := publish("tools", "src/README.MD", ArtifactMaterial, ArtifactMaterial)
	file := publish("tools", "src/README.MD", ArtifactFile, ArtifactFile)
	publish("source", "main.py", "", ArtifactFile)
	publish("data", "a.csv", "", ArtifactFile)
	publish("archive", "REPORT.PDF.zip", "", ArtifactFile)
	publish("book", "book.PDF", "", ArtifactMaterial)
	publish("manual", "doc.unknown", ArtifactMaterial, ArtifactMaterial)
	docs, err := s.DomainArtifactsByKind(ctx, p, 0, "", true, 0, ArtifactMaterial)
	requireP0(t, err)
	if len(docs) != 4 {
		t.Fatal(docs)
	}
	files, err := s.DomainArtifactsByKind(ctx, p, 0, "tools", true, 0, ArtifactFile)
	requireP0(t, err)
	if len(files) != 1 || files[0].ID != file.ID || files[0].ResearchReport {
		t.Fatal(files)
	}
	other, err := s.CreateProject(ctx, "elsewhere", "elsewhere")
	requireP0(t, err)
	foreign, err := s.CreateExploration(ctx, other.ID, nil, "", "foreign", 1, 0)
	requireP0(t, err)
	if _, _, err = s.ReadDomainChunk(ctx, p, foreign.ID, file.ID, false, 0, 16); err == nil {
		t.Fatal("cross-project file read")
	}
	choice := DependencyChoice{ArtifactID: first.ID, Inherit: true, Latest: true}
	_, _, e, err := s.CreateResearch(ctx, ResearchStart{ProjectID: p, Title: "typed", Scope: m2Scope(1), Dependencies: []DependencyChoice{choice}})
	requireP0(t, err)
	receipts := m2Receipts(t, ctx, s, e, []string{"https://example.org/p1"})
	raw, err := json.Marshal(m2Snapshot(1, 1, receipts, nil))
	requireP0(t, err)
	v, validation, err := s.SubmitResearch(ctx, p, e.ID, raw)
	requireP0(t, err)
	if !validation.OK {
		t.Fatal(validation)
	}
	edit, err := s.ReviseExploration(ctx, e.ID, ExplorationEdit{Expected: e.Revision, Unpin: &ArtifactUnpin{ProjectID: p, ArtifactID: first.ID, RemoveDependency: true}})
	requireP0(t, err)
	if !edit.Replaced || len(edit.Task.Dependencies) != 0 || edit.Task.Revision != e.Revision+1 {
		t.Fatal(edit.Task)
	}
	period, err := s.ResearchPeriodByTask(ctx, p, e.ID)
	requireP0(t, err)
	if period.CurrentDependencies == nil || len(period.CurrentDependencies) != 0 {
		t.Fatal("last dependency retained")
	}
	preview, err := s.ContinuePreview(ctx, p, ResearchContinue{ProjectID: p, VersionID: v.ID})
	requireP0(t, err)
	if len(preview.Dependencies) != 1 || preview.Dependencies[0].ArtifactID != latest.ID {
		t.Fatal("old version or latest compatible kind lost", preview)
	}
}
