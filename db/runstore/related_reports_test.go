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
