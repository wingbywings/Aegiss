package runstore

import (
	"encoding/json"
	"fmt"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestReportMatchingOrderAndConflict(t *testing.T) {
	root := t.TempDir()
	requireP0(t, os.Mkdir(filepath.Join(root, "3"), 0700))
	ctx := WithReportDirectory(t.Context(), root)
	g := IndexEvidence(nil, nil)
	for i, body := range []string{"overview", "checklist", "incomplete"} {
		name := fmt.Sprintf("%d.md", i)
		requireP0(t, os.WriteFile(filepath.Join(root, "3", name), []byte(body), 0600))
		g.fields[int64(i+1)] = EvidenceFields{Delivery: name, DeliveryDigest: toolreceipt.Hash([]byte(body))}
	}
	read := func(f, s int64) reportRead {
		return reportRead{TaskReport: TaskReport{Task: s, Digest: "old"}, fact: f}
	}
	cited := map[int64]bool{1: true, 2: true, 3: true}
	group := reportGroup{Sources: []int64{2, 1}, Extend: true}
	reads := []reportRead{read(1, 2), read(2, 1), read(2, 2)}
	for range 2 {
		for range 2 {
			out, err := g.matchReports(ctx, 3, []reportGroup{group}, reads, cited)
			requireP0(t, err)
			if len(out) != 1 || out[0].Name != "1.md" {
				t.Fatal(out)
			}
			slices.Reverse(reads)
		}
		slices.Reverse(group.Sources)
	}
	for _, tc := range []struct {
		code  string
		reads []reportRead
	}{
		{"report_conflict", reads[:2]},
		{"report_ambiguous", append(slices.Clone(reads), read(1, 1))},
		{"report_read_missing", reads[0:1]},
	} {
		_, err := g.matchReports(ctx, 3, []reportGroup{group}, tc.reads, cited)
		if p := AsProofGap(err); p == nil || p.Code != tc.code {
			t.Fatalf("%s: %v", tc.code, err)
		}
	}
	group.Items = addedItems("add checklist")
	group.Sources = []int64{1}
	_, err := g.matchReports(ctx, 3, []reportGroup{group}, []reportRead{read(3, 1), read(2, 1)}, cited)
	requireP0(t, err)
}

func TestProofStallRevisionAndDispatch(t *testing.T) {
	t.Setenv("AEGISS_PROOF_STALL_LIMIT", "3")
	ctx, s, e := p0Task(t)
	es := s.ExplorationGraph(e.ID)
	goal, _ := p0Claim(t, ctx, es)
	for i, call := range []string{"a", "b", "b", "c", "d"} {
		p, err := es.RecordProofGap(ctx, goal, call, ProofGap{Code: "report_conflict", Message: "no common output", Candidates: []string{fmt.Sprint(i)}})
		requireP0(t, err)
		if p.Stalled != (i >= 3) {
			t.Fatalf("%d: %+v", i, p)
		}
	}
	check := func(id int64, b, a bool) {
		t.Helper()
		blocked, all, err := s.ExplorationGraph(e.ID).ProofWait(ctx, id)
		requireP0(t, err)
		if blocked != b || all != a {
			t.Fatalf("blocked=%v all=%v", blocked, all)
		}
	}
	check(goal, true, true)
	var n int
	requireP0(t, s.pool.QueryRowContext(ctx, "SELECT count(*) FROM public.task_activities WHERE exploration_id=$1 AND tool='proof-stalled'", e.ID).Scan(&n))
	if n != 1 {
		t.Fatal(n)
	}
	other, err := es.AddNode(ctx, "goal", map[string]any{"summary": "another"}, 0, "open", "planner")
	requireP0(t, err)
	check(other, false, false)
	check(goal, true, false)
	check(0, true, false)
	_, err = es.RecordProofGap(ctx, goal, "e", ProofGap{Code: "report_coverage", Message: "missing SkyDive"})
	requireP0(t, err)
	check(goal, false, false)
	for _, call := range []string{"f", "g"} {
		_, err = es.RecordProofGap(ctx, goal, call, ProofGap{Code: "report_coverage", Message: "missing SkyDive"})
		requireP0(t, err)
	}
	check(goal, true, false)
	newGoal := "new revision"
	_, err = s.ReviseExploration(ctx, e.ID, ExplorationEdit{Goal: &newGoal})
	requireP0(t, err)
	check(goal, false, false)
}

func TestResearchReportIndexIgnoresLastChecklist(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	legacy, err := s.CreateExploration(ctx, project, nil, "", "original program", 1, 0)
	requireP0(t, err)
	source, err := s.CreateExploration(ctx, project, nil, "", "published inputs", 1, 0)
	requireP0(t, err)
	a, err := s.PublishDomainArtifact(ctx, project, DomainArtifact{Task: &source.ID, Path: "guide.md", Name: "guide"}, []byte("guide"))
	requireP0(t, err)
	request := fmt.Sprintf("本期报告包含新增/关闭市场。补充背景与复用要求：请读取 source_task=%d 的发布成果，优先查看 id=%d。该交付包汇集任务 #%d 的程序。", source.ID, a.ID, legacy.ID)
	_, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "weekly", Scope: m2Scope(1), Description: request})
	requireP0(t, err)
	receipts := m2Receipts(t, ctx, s, exp, []string{"https://example.org/p1"})
	raw, _ := json.Marshal(m2Snapshot(1, 1, receipts, nil))
	v, val, err := s.SubmitResearch(ctx, project, exp.ID, raw)
	requireP0(t, err)
	if !val.OK {
		t.Fatal(val)
	}
	g := s.ExplorationGraph(exp.ID)
	nodes, err := g.ListNodes(ctx)
	requireP0(t, err)
	var goal int64
	for _, n := range nodes {
		if n.Kind == "goal" {
			goal = n.ID
		}
	}
	root := t.TempDir()
	ctx = WithReportDirectory(ctx, root)
	dir := filepath.Join(root, fmt.Sprint(exp.ID))
	requireP0(t, os.Mkdir(dir, 0700))
	reuse, err := g.AddNode(ctx, "goal", map[string]any{"summary": fmt.Sprintf("核验 source_task=%d 的复用清单", source.ID)}, 0, "open", "goals")
	requireP0(t, err)
	_, err = g.AddNode(ctx, "intent", map[string]any{"summary": "prepare reports"}, 0, "open", "planner")
	requireP0(t, err)
	n, err := g.ClaimNextIntent(ctx, "work#2")
	requireP0(t, err)
	c := WithExecution(ctx, n.Revision, n.AttemptID)
	record := func(name string, ids []int64) int64 {
		requireP0(t, os.WriteFile(filepath.Join(dir, name), []byte("checked "+name), 0600))
		p := map[string]any{"evidence": "observed", "delivery": name}
		if len(ids) > 0 {
			p["receipt_ids"] = ids
		}
		f, err := g.RecordWorkerFact(c, n.ID, n.Owner, p)
		requireP0(t, err)
		return f
	}
	overview := record("overview.md", nil)
	rid, err := g.BeginReceipt(c, n.ID, "domain_library")
	requireP0(t, err)
	requireP0(t, g.FinishReceipt(c, rid, "ok", toolreceipt.Result{Target: fmt.Sprintf("artifact:%d", a.ID), Digest: a.Digest, Size: int64(a.Size)}))
	checklist := record("checklist.md", []int64{rid})
	requireP0(t, g.SetIntentState(c, n.ID, []string{"running"}, "done", ""))
	requireP0(t, g.ProveGoal(ctx, goal, []int64{overview}, "overview.md"))
	requireP0(t, g.ProveGoal(ctx, reuse, []int64{checklist}, "checklist.md"))
	current, err := g.ReportsCurrent(ctx)
	requireP0(t, err)
	if !current {
		t.Fatal("unexpected preflight failure")
	}
	requireP0(t, s.SetExplorationStatus(ctx, exp.ID, "achieved", "checklist.md"))
	next, err := s.CreateExploration(ctx, project, nil, "", fmt.Sprintf("read task #%d report", exp.ID), 1, 0)
	requireP0(t, err)
	report, err := s.RelatedReport(ctx, project, next.ID, 0, exp.ID)
	requireP0(t, err)
	if report.ResearchVersion != v.ID || report.Content != v.Report || report.Content == "" {
		t.Fatal("wrong report")
	}
	_, err = s.pool.ExecContext(ctx, "UPDATE public.research_versions SET withdrawn_at=now() WHERE id=$1", v.ID)
	requireP0(t, err)
	if _, err = s.RelatedReport(ctx, project, next.ID, 0, exp.ID); err == nil {
		t.Fatal("read withdrawn research")
	}
}

func TestSeparateReportUpdatesAndNoImplicitPrimary(t *testing.T) {
	ctx, s, e := p0Task(t)
	root := t.TempDir()
	requireP0(t, os.Mkdir(filepath.Join(root, fmt.Sprint(e.ID)), 0700))
	ctx = WithReportDirectory(ctx, root)
	g := IndexEvidence(nil, nil)
	var reads []reportRead
	for i, body := range []string{"Item Alpha", "Item Beta"} {
		name := fmt.Sprintf("%d.md", i)
		requireP0(t, os.WriteFile(filepath.Join(root, fmt.Sprint(e.ID), name), []byte(body), 0600))
		id := int64(i + 1)
		g.fields[id] = EvidenceFields{Delivery: name, DeliveryDigest: toolreceipt.Hash([]byte(body))}
		reads = append(reads, reportRead{TaskReport: TaskReport{Task: id, Digest: "old"}, fact: id})
	}
	plan := parseReportRequirements("更新任务#1的报告添加 Alpha；更新任务#2的报告添加 Beta")
	cited := map[int64]bool{1: true, 2: true}
	outputs, err := g.matchReports(ctx, e.ID, plan.Groups, reads, cited)
	requireP0(t, err)
	if len(outputs) != 2 {
		t.Fatal(outputs)
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	requireP0(t, err)
	defer tx.Rollback()
	primary, err := g.primaryReport(ctx, tx, e.ID, "", cited, outputs)
	requireP0(t, err)
	if primary == nil || primary.Name != "" {
		t.Fatal("expected explicit no-default marker")
	}
	primary, err = g.primaryReport(ctx, tx, e.ID, "1.md", cited, outputs)
	requireP0(t, err)
	if primary.Name != "1.md" {
		t.Fatal(primary)
	}
}
