package runstore

import (
	"os"
	"path/filepath"
	"slices"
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
