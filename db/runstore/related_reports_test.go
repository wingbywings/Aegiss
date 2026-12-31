package runstore

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRelatedReportBoundaries(t *testing.T) {
	if !slices.Equal(RelatedTasks("结合任务#2、Task #7 和任务＃2，忽略 #5 和 task #0"), []int64{2, 7}) {
		t.Fatal("reference parsing")
	}
	if ids := RelatedTasks(`source_task=2，任务 #1，source_task: 7，"source_task":8，source_task=2，other_source_task=4，source_task=5x，source_task=-3`); !slices.Equal(ids, []int64{2, 1, 7, 8}) {
		t.Fatal(ids)
	}
	root := t.TempDir()
	ctx := WithReportDirectory(t.Context(), root)
	if err := os.Mkdir(filepath.Join(root, "2"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "2", "report.md")
	if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(root, "2", "alias.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "2"), filepath.Join(root, "3")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"alias.md", "../2/report.md", ".secret.md", "report.exe", "/report.md", "i66/report.md"} {
		if _, err := readReport(ctx, 2, p); err == nil {
			t.Fatal(p)
		}
	}
	if _, err := readReport(ctx, 3, "report.md"); err == nil {
		t.Fatal("directory symlink")
	}
	if err := os.WriteFile(path, make([]byte, reportLimit+1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readReport(ctx, 2, "report.md"); err == nil {
		t.Fatal("oversize")
	}
	source := TaskReport{Digest: "old", Items: []string{"Grok Bot", "Muse", "Cue", "Dots", "Orca"}}
	for _, bad := range []string{"Grok Bot Muse Cue Dots Orca SkyDive", "| Grok Bot | Muse | Cue | Dots | Orca | SkyDive |", "| Grok Bot | yes |\n| Muse | yes |\n| Cue | yes |\n| Dots | yes |\n| Orca | yes |\nSkyDive"} {
		if verifyCoverage("新添加skydive机器人", source, &TaskReport{Digest: "new", Content: bad}) == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestIntentActivityPage(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(err)
	defer s.Close()
	check(s.SetInitialPassword(ctx, []byte("test")))
	p, err := s.CreateProject(ctx, "trace", "trace-case")
	check(err)
	e, err := s.CreateExploration(ctx, p.ID, nil, "", "retrieve", 1, 0)
	check(err)
	g := s.ExplorationGraph(e.ID)
	id, err := g.AddNode(ctx, "intent", map[string]any{"summary": "fetch"}, 0, "running", "planner")
	check(err)
	_, err = s.pool.ExecContext(ctx, `INSERT INTO public.task_activities(exploration_id,intent_id,kind,summary,is_error)
 SELECT $1,$2,CASE WHEN i=130 THEN 'result' WHEN i=131 THEN 'usage' ELSE 'tool_result' END,
 CASE WHEN i=111 THEN 'EXISTS: report.md' WHEN i=112 THEN 'denied' ELSE i::text END,i=112
 FROM generate_series(1,131) AS events(i) ORDER BY events.i`, e.ID, id)
	check(err)
	page, err := g.ListIntentActivities(ctx, id, 40)
	check(err)
	if len(page) != 40 || page[20].Summary != "EXISTS: report.md" || page[39].Summary != "130" {
		t.Fatalf("unexpected tail: %d entries", len(page))
	}
	prev, err := g.IntentActivityPage(ctx, id, page[0].ID, 3)
	check(err)
	if len(prev) != 3 || prev[0].Summary != "88" || prev[2].Summary != "90" {
		t.Fatal(prev)
	}
	status, err := g.IntentSummary(ctx, id)
	check(err)
	if status.Count != 130 || status.Output != "130" || status.LastError != "denied" {
		t.Fatal(status)
	}
}

func TestPublishedReportPathAndSelection(t *testing.T) {
	for _, good := range []string{"final_report.md", "notes.txt", "data/final_report.md", "nested/dir/summary.MD"} {
		if !publishedReportPath(good) {
			t.Fatalf("expected valid published report path: %s", good)
		}
	}
	for _, bad := range []string{
		"",
		"/final_report.md",
		"data/",
		"README.md",
		"00_README.md",
		"docs/readme.txt",
		"mcp/1/2.md",
		"MCP/1/2.txt",
		".hidden.md",
		"docs/.secret.md",
		"../final_report.md",
		"docs/../final_report.md",
		"a\\b.md",
		"a\nb.md",
		"a\x00.md",
		"archive.zip",
		"report.pdf",
	} {
		if publishedReportPath(bad) {
			t.Fatalf("expected rejected published report path: %q", bad)
		}
	}

	cand := func(id int64, path, digest string) publishedReportCandidate {
		return publishedReportCandidate{ID: id, Path: path, Digest: digest, Content: digest}
	}
	// Single non-README published report succeeds without summary mention.
	got, ok := selectPublishedReport([]publishedReportCandidate{
		cand(10, "README.md", "readme"),
		cand(9, "final_report.md", "v2"),
		cand(8, "final_report.md", "v1"),
	}, "generic summary", false)
	if !ok || got.ID != 9 || got.Digest != "v2" {
		t.Fatalf("expected newest final_report.md (id=9), got %+v ok=%v", got, ok)
	}
	// README-only fails.
	if _, ok := selectPublishedReport([]publishedReportCandidate{cand(1, "README.md", "r")}, "README.md", false); ok {
		t.Fatal("README-only must not match published report")
	}
	// Two distinct reports without unique summary mention remain ambiguous.
	two := []publishedReportCandidate{cand(2, "scan_report.md", "scan"), cand(1, "docs/final_report.md", "final")}
	if _, ok := selectPublishedReport(two, "completed both", false); ok {
		t.Fatal("ambiguous distinct reports must be rejected")
	}
	if _, ok := selectPublishedReport(two, "scan_report.md and final_report.md", false); ok {
		t.Fatal("summary naming both reports must stay ambiguous")
	}
	// Subdirectory path matched uniquely by basename in summary.
	if got, ok := selectPublishedReport(two, "see final_report.md for results", false); !ok || got.ID != 1 {
		t.Fatalf("expected basename match id=1, got %+v ok=%v", got, ok)
	}
	// Legacy requireSummary=true requires root-level non-nested path named in summary.
	if _, ok := selectPublishedReport([]publishedReportCandidate{cand(3, "final_report.md", "f")}, "no filename", true); ok {
		t.Fatal("legacy mode must require summary mention")
	}
	if _, ok := selectPublishedReport([]publishedReportCandidate{cand(4, "docs/final_report.md", "f")}, "final_report.md", true); ok {
		t.Fatal("legacy mode must require root-level filename")
	}
	if got, ok := selectPublishedReport([]publishedReportCandidate{cand(5, "final_report.md", "f")}, "see final_report.md", true); !ok || got.ID != 5 {
		t.Fatalf("expected legacy root-level summary match id=5, got %+v ok=%v", got, ok)
	}
	if got, ok := selectPublishedReport([]publishedReportCandidate{cand(6, "README.md", "r")}, "see README.md", true); !ok || got.ID != 6 {
		t.Fatalf("expected legacy mode to keep root README compatibility, got %+v ok=%v", got, ok)
	}
}

func TestMergeReportReadsAndExtractItems(t *testing.T) {
	base := []reportRead{
		{TaskReport: TaskReport{Task: 22, Version: 8, Digest: "abc"}, fact: 100},
		{TaskReport: TaskReport{Task: 22, Version: 0, Digest: "def"}, fact: 101},
	}
	extra := []reportRead{
		{TaskReport: TaskReport{Task: 22, Version: 8, Digest: "abc"}, fact: 100},
		{TaskReport: TaskReport{Task: 22, Version: 8, Digest: "abc"}, fact: 102},
	}
	merged := mergeReportReads(base, extra)
	if len(merged) != 3 || merged[0].fact != 100 || merged[1].fact != 101 || merged[2].fact != 102 {
		t.Fatalf("unexpected merged reads: %+v", merged)
	}
	goal := "对比报告\n- Alpha\n- Beta\n- Gamma"
	content := "| 产品 | 分数 |\n|---|---|\n| Alpha | 10 |\n| Gamma | 8 |\n"
	items := extractReportItems(goal, content, []string{"Alpha"})
	if !slices.Equal(items, []string{"Alpha", "Gamma"}) {
		t.Fatalf("unexpected extracted items: %v", items)
	}
}

func TestUnifiedMigrationPreservesResearchReports(t *testing.T) {
	ctx, dsn, db := newAegissTestDatabase(t)
	conn, err := db.Conn(ctx)
	requireP0(t, err)
	defer conn.Close()

	files, err := fs.Glob(migrations, "migrations/*.sql")
	requireP0(t, err)
	if len(files) < 101 {
		t.Fatalf("expected at least 101 migrations, got %d", len(files))
	}
	for i, file := range files[:100] {
		data, rerr := migrations.ReadFile(file)
		requireP0(t, rerr)
		requireP0(t, applyAegissMigration(ctx, conn, i+1, fmt.Sprintf("%x", sha256.Sum256(data)), string(data), nil))
	}

	var projID, seriesID, expValid, expWithdrawn, period1, period2, verValid, verWithdrawn int64
	requireP0(t, conn.QueryRowContext(ctx, `INSERT INTO public.projects(name) VALUES ('hist') RETURNING id`).Scan(&projID))
	requireP0(t, conn.QueryRowContext(ctx, `INSERT INTO public.research_series(project_id,title) VALUES ($1,'series') RETURNING id`, projID).Scan(&seriesID))
	requireP0(t, conn.QueryRowContext(ctx, `INSERT INTO public.explorations(project_id,description,goal,max_workers,status,revision) VALUES ($1,'desc','valid goal',1,'achieved',1) RETURNING id`, projID).Scan(&expValid))
	requireP0(t, conn.QueryRowContext(ctx, `INSERT INTO public.explorations(project_id,description,goal,max_workers,status,revision) VALUES ($1,'desc','withdrawn goal',1,'achieved',1) RETURNING id`, projID).Scan(&expWithdrawn))
	requireP0(t, conn.QueryRowContext(ctx, `INSERT INTO public.research_periods(project_id,series_id,period_no,exploration_id,frozen_input,frozen_digest) VALUES ($1,$2,1,$3,'{}'::jsonb,'d1') RETURNING id`, projID, seriesID, expValid).Scan(&period1))
	requireP0(t, conn.QueryRowContext(ctx, `INSERT INTO public.research_periods(project_id,series_id,period_no,exploration_id,frozen_input,frozen_digest) VALUES ($1,$2,2,$3,'{}'::jsonb,'d2') RETURNING id`, projID, seriesID, expWithdrawn).Scan(&period2))

	validBody := "# Migrated Research Report\nConfirmed metrics."
	validDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(validBody)))
	requireP0(t, conn.QueryRowContext(ctx, `INSERT INTO public.research_versions(project_id,series_id,period_id,exploration_id,revision,data,report,digest,status) VALUES ($1,$2,$3,$4,1,'{}'::jsonb,$5,$6,'confirmed') RETURNING id`, projID, seriesID, period1, expValid, validBody, validDigest).Scan(&verValid))

	withdrawnBody := "# Withdrawn Research Report"
	withdrawnDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(withdrawnBody)))
	requireP0(t, conn.QueryRowContext(ctx, `INSERT INTO public.research_versions(project_id,series_id,period_id,exploration_id,revision,data,report,digest,status,withdrawn_at) VALUES ($1,$2,$3,$4,1,'{}'::jsonb,$5,$6,'withdrawn',now()) RETURNING id`, projID, seriesID, period2, expWithdrawn, withdrawnBody, withdrawnDigest).Scan(&verWithdrawn))

	validIdx, _ := json.Marshal(TaskReport{ResearchVersion: verValid, Revision: 1, Task: expValid, Name: "period1.md", Digest: validDigest})
	_, err = conn.ExecContext(ctx, `INSERT INTO public.task_activities(exploration_id,worker,kind,summary,detail,attempt_id) VALUES ($1,'system','report_index','old', $2, 0)`, expValid, string(validIdx))
	requireP0(t, err)
	withdrawnIdx, _ := json.Marshal(TaskReport{ResearchVersion: verWithdrawn, Revision: 1, Task: expWithdrawn, Name: "period2.md", Digest: withdrawnDigest})
	_, err = conn.ExecContext(ctx, `INSERT INTO public.task_activities(exploration_id,worker,kind,summary,detail,attempt_id) VALUES ($1,'system','report_index','old', $2, 0)`, expWithdrawn, string(withdrawnIdx))
	requireP0(t, err)

	// Upgrade v100 -> latest (includes 000101 migration).
	requireP0(t, migrateAegiss(ctx, conn, nil))

	store, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	defer store.Close()

	// Create a new task explicitly referencing both historical explorations.
	reader, err := store.CreateExploration(ctx, projID, nil, fmt.Sprintf("compare task #%d and task #%d", expValid, expWithdrawn), "follow up", 1, 0)
	requireP0(t, err)

	rep, err := store.RelatedReport(ctx, projID, reader.ID, 0, expValid)
	requireP0(t, err)
	if rep.Content != validBody || rep.Digest != validDigest || rep.Name != "period1.md" || rep.Version == 0 || rep.ResearchVersion != 0 {
		t.Fatalf("unexpected migrated report: %+v", rep)
	}

	if _, err := store.RelatedReport(ctx, projID, reader.ID, 0, expWithdrawn); !errors.Is(err, errReport) {
		t.Fatalf("expected withdrawn research report to remain unavailable (errReport), got %v", err)
	}
}

func TestOriginalUnifiedMigrationChecksum(t *testing.T) {
	data, err := migrations.ReadFile("migrations/000101_unified_continuous_tasks.sql")
	requireP0(t, err)
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != "f2679b374664c2206ef91883a57805c3e8912ab6dc41b6e145728e88b9c86654" {
		t.Fatalf("000101 checksum %s, want the applied production checksum", got)
	}
}

func TestUnifiedMigrationAcceptsMainChecksum(t *testing.T) {
	ctx, _, db := newAegissTestDatabase(t)
	conn, err := db.Conn(ctx)
	requireP0(t, err)
	defer conn.Close()

	requireP0(t, migrateAegiss(ctx, conn, nil))
	_, err = db.ExecContext(ctx, `DELETE FROM public.schema_migrations WHERE version>=104`)
	requireP0(t, err)
	_, err = db.ExecContext(ctx, `UPDATE public.schema_migrations SET checksum=$1 WHERE version=101`, mainUnifiedMigration101Checksum)
	requireP0(t, err)
	requireP0(t, migrateAegiss(ctx, conn, nil))

	var count int
	requireP0(t, db.QueryRowContext(ctx, `SELECT count(*) FROM public.schema_migrations WHERE version IN (104, 105)`).Scan(&count))
	if count != 2 {
		t.Fatalf("expected migrations 104 and 105 to be applied, got %d", count)
	}

	_, err = db.ExecContext(ctx, `UPDATE public.schema_migrations SET checksum=$1 WHERE version=101`, strings.Repeat("0", 64))
	requireP0(t, err)
	if err = migrateAegiss(ctx, conn, nil); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error for invalid 101 checksum, got %v", err)
	}
}

func TestRepairLegacyResearchReportIndex(t *testing.T) {
	ctx, dsn, db := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	defer store.Close()
	requireP0(t, store.SetInitialPassword(ctx, []byte("fixture")))

	proj, err := store.CreateProject(ctx, "repair", "repair-case")
	requireP0(t, err)
	source, err := store.CreateExploration(ctx, proj.ID, nil, "desc", "historical report", 1, 0)
	requireP0(t, err)
	_, err = db.ExecContext(ctx, `UPDATE public.explorations SET status='achieved' WHERE id=$1`, source.ID)
	requireP0(t, err)

	body := "# Recovered Research Report\nConfirmed metrics."
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	var artifactID int64
	requireP0(t, db.QueryRowContext(ctx, `INSERT INTO public.domain_artifacts(
project_id, source_task, source_path, name, summary, version, content, digest, body, is_material, kind
) VALUES ($1,$2,'research-v9.md',$3,'Migrated continuous research report',1,$4,$5,$6,false,'material') RETURNING id`,
		proj.ID, source.ID, fmt.Sprintf("research-report-%d-v9.md", source.ID), []byte(body), digest, body).Scan(&artifactID))

	idx, err := json.Marshal(TaskReport{ResearchVersion: 9, Revision: 1, Task: source.ID, Name: "research-v9.md", Digest: digest})
	requireP0(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO public.task_activities(exploration_id,worker,kind,summary,detail,attempt_id) VALUES ($1,'system','report_index','old',$2,0)`, source.ID, string(idx))
	requireP0(t, err)

	_, err = db.ExecContext(ctx, `DELETE FROM public.schema_migrations WHERE version>=104`)
	requireP0(t, err)
	conn, err := db.Conn(ctx)
	requireP0(t, err)
	defer conn.Close()
	requireP0(t, migrateAegiss(ctx, conn, nil))

	reader, err := store.CreateExploration(ctx, proj.ID, nil, fmt.Sprintf("compare task #%d", source.ID), "follow up", 1, 0)
	requireP0(t, err)
	rep, err := store.RelatedReport(ctx, proj.ID, reader.ID, 0, source.ID)
	requireP0(t, err)
	if rep.Content != body || rep.Digest != digest || rep.Name != "research-v9.md" || rep.Version != artifactID || rep.ResearchVersion != 0 {
		t.Fatalf("unexpected repaired report: %+v", rep)
	}
}
