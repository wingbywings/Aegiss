package runstore

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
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
		return &TaskFileBatch{
			Dependencies: []DependencyChoice{
				{ArtifactID: fixed.ID, Import: true, Inherit: true},
				{ArtifactID: follow.ID, Import: true, Inherit: true, Latest: true},
				{ArtifactID: once.ID},
			},
			Stage:   func(name string, data []byte) error { files[name] = string(data); return nil },
			Install: func(id int64) error { installs++; return nil },
		}
	}
	runBatch := func() *TaskFileBatch {
		return &TaskFileBatch{
			Stage:   func(name string, data []byte) error { files[name] = string(data); return nil },
			Install: func(id int64) error { installs++; return nil },
		}
	}
	e, err := s.CreateExplorationWithFiles(ctx, project, nil, "test", "reuse artifacts", 1, 0, true, batch())
	requireP0(t, err)
	if len(e.Dependencies) != 3 || len(files) != 2 || installs != 1 {
		t.Fatal(e, files, installs)
	}
	publish("code.zip", "code v2", &source.ID)
	next := publish("inputs.csv", "data v2", &source.ID)
	publish("inputs.csv", "wrong publisher", nil)
	check := func(deps []TaskDependency) {
		t.Helper()
		if len(deps) != 2 || deps[0].ArtifactID != fixed.ID || deps[1].ArtifactID != next.ID || deps[1].Digest != next.Digest || deps[1].Version != 2 {
			t.Fatal(deps)
		}
	}
	now := time.Now().UTC()
	cfg := TriggerConfig{
		Kind:          "schedule",
		WorkspaceMode: WorkspaceModeClean,
		Carryover:     true,
		Schedule:      m3Config().Schedule,
		Limits:        m3Config().Limits,
	}
	tr, err := s.SaveTaskTrigger(ctx, project, e.ID, cfg, now)
	requireP0(t, err)
	tr, err = s.SwitchTaskTrigger(ctx, project, tr.ID, tr.Revision, true, now)
	requireP0(t, err)
	requireP0(t, s.SetExplorationStatus(ctx, e.ID, "cancelled", "done"))
	files = map[string]string{}
	f, err := s.DispatchTaskTrigger(ctx, project, tr.ID, 0, "", *tr.Next, runBatch())
	requireP0(t, err)
	started, err := s.GetExploration(ctx, f.Task)
	requireP0(t, err)
	check(started.Dependencies)
	if installs != 2 {
		t.Fatal(installs)
	}
	if files[started.Dependencies[0].WorkspacePath] != "code v1" || files[started.Dependencies[1].WorkspacePath] != "data v2" {
		t.Fatal(files)
	}
	requireP0(t, s.SetExplorationStatus(ctx, f.Task, "cancelled", "done"))
	broken := runBatch()
	broken.Install = func(int64) error { return errors.New("simulated import conflict") }
	failed, err := s.DispatchTaskTrigger(ctx, project, tr.ID, tr.Revision, "failed-import", tr.Next.Add(24*time.Hour), broken)
	requireP0(t, err)
	if failed.State != "skipped" || failed.Task != 0 || failed.Reason != "dependency_import_failed" {
		t.Fatal(failed)
	}
	requireP0(t, s.WithdrawDomainArtifact(ctx, project, fixed.ID))
	var nextSlot time.Time
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT next_slot FROM public.workbench_triggers WHERE id=$1`, tr.ID).Scan(&nextSlot))
	fire, err := s.DispatchTaskTrigger(ctx, project, tr.ID, 0, "", nextSlot, runBatch())
	requireP0(t, err)
	if fire.State != "skipped" || fire.Reason != "dependency_unavailable" || fire.Task != 0 || installs != 2 {
		t.Fatal(fire)
	}
	var inbox int
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT count(*) FROM public.research_inbox WHERE project_id=$1`, project).Scan(&inbox))
	if inbox == 0 {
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
	files, err := fs.Glob(migrations, "migrations/*.sql")
	requireP0(t, err)
	conn, err := pool.Conn(ctx)
	requireP0(t, err)
	defer conn.Close()
	for i, file := range files[:71] {
		data, err := migrations.ReadFile(file)
		requireP0(t, err)
		requireP0(t, applyAegissMigration(ctx, conn, i+1, fmt.Sprintf("%x", sha256.Sum256(data)), string(data), nil))
	}
	e := Exploration{Goal: "legacy", Status: "open"}
	requireP0(t, conn.QueryRowContext(ctx, `WITH p AS (INSERT INTO public.projects(name) VALUES ('previous') RETURNING id)
 INSERT INTO public.explorations(project_id,description,goal,max_workers,deadline_unix,status) SELECT id,'',$1,1,0,$2 FROM p RETURNING id`, e.Goal, e.Status).Scan(&e.ID))
	s, err := OpenAegiss(ctx, dsn)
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
	e, err := s.CreateExploration(ctx, p, nil, "edits", "reuse edits", 1, 0)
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
	publish("job.zip", "v2")
	now := time.Now().UTC()
	cfg := TriggerConfig{
		Kind:          "schedule",
		WorkspaceMode: WorkspaceModeClean,
		Carryover:     true,
		Schedule:      m3Config().Schedule,
		Limits:        m3Config().Limits,
	}
	tr, err := s.SaveTaskTrigger(ctx, p, e.ID, cfg, now)
	requireP0(t, err)
	tr, err = s.SwitchTaskTrigger(ctx, p, tr.ID, tr.Revision, true, now)
	requireP0(t, err)
	requireP0(t, s.SetExplorationStatus(ctx, e.ID, "cancelled", "done"))
	fire, err := s.DispatchTaskTrigger(ctx, p, tr.ID, 0, "", *tr.Next, batch())
	requireP0(t, err)
	if fire.Task == 0 || len(staged) != 2 || staged[1] != "v2" {
		t.Fatal(fire, staged)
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
	e, err := s.CreateExplorationWithFiles(ctx, p, nil, "typed", "typed deps", 1, 0, true, &TaskFileBatch{Dependencies: []DependencyChoice{choice}})
	requireP0(t, err)
	requireP0(t, s.SetExplorationStatus(ctx, e.ID, "cancelled", "done"))
	now := time.Now().UTC()
	cfg := TriggerConfig{
		Kind:          "schedule",
		WorkspaceMode: WorkspaceModeClean,
		Carryover:     true,
		Schedule:      m3Config().Schedule,
		Limits:        m3Config().Limits,
	}
	tr, err := s.SaveTaskTrigger(ctx, p, e.ID, cfg, now)
	requireP0(t, err)
	tr, err = s.SwitchTaskTrigger(ctx, p, tr.ID, tr.Revision, true, now)
	requireP0(t, err)
	fire, err := s.DispatchTaskTrigger(ctx, p, tr.ID, 0, "", *tr.Next, &TaskFileBatch{})
	requireP0(t, err)
	child, err := s.GetExploration(ctx, fire.Task)
	requireP0(t, err)
	if len(child.Dependencies) != 1 || child.Dependencies[0].ArtifactID != latest.ID {
		t.Fatal("latest compatible kind lost", child.Dependencies)
	}
	eUnpin, err := s.CreateExplorationWithFiles(ctx, p, nil, "unpin", "unpin typed deps", 1, 0, true, &TaskFileBatch{Dependencies: []DependencyChoice{choice}})
	requireP0(t, err)
	edit, err := s.ReviseExploration(ctx, eUnpin.ID, ExplorationEdit{Expected: eUnpin.Revision, Unpin: &ArtifactUnpin{ProjectID: p, ArtifactID: first.ID, RemoveDependency: true}})
	requireP0(t, err)
	if !edit.Replaced || len(edit.Task.Dependencies) != 0 || edit.Task.Revision != eUnpin.Revision+1 {
		t.Fatal(edit.Task)
	}
}
