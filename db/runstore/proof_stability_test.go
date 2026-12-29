package runstore

import (
	"encoding/json"
	"fmt"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

func TestMultiDeliveryPublishedReportFallbackAndArtifactProof(t *testing.T) {
	t.Setenv("AEGISS_REPORT_POLICY", "")
	ctx, s, src := p0Task(t)
	root := t.TempDir()
	ctx = WithReportDirectory(ctx, root)
	srcDir := filepath.Join(root, fmt.Sprint(src.ID))
	requireP0(t, os.Mkdir(srcDir, 0700))

	srcGraph := s.ExplorationGraph(src.ID)
	srcGoal, srcIntent := p0Claim(t, ctx, srcGraph)
	sc := WithExecution(ctx, srcIntent.Revision, srcIntent.AttemptID)
	writeDelivery := func(name, body string) int64 {
		requireP0(t, os.WriteFile(filepath.Join(srcDir, name), []byte(body), 0600))
		f, err := srcGraph.RecordWorkerFact(sc, srcIntent.ID, srcIntent.Owner, map[string]any{"evidence": body, "delivery": name})
		requireP0(t, err)
		return f
	}
	f1 := writeDelivery("scan.md", "scan details")
	f2 := writeDelivery("final_report.md", "final v1")
	requireP0(t, srcGraph.SetIntentState(sc, srcIntent.ID, []string{"running"}, "done", ""))
	requireP0(t, srcGraph.ProveGoal(ctx, srcGoal, []int64{f1, f2}, "multi delivery"))
	requireP0(t, s.SetExplorationStatus(ctx, src.ID, "achieved", "done"))

	consumer, err := s.CreateExploration(ctx, src.ProjectID, nil, "", fmt.Sprintf("参考任务#%d的报告，输出本期对比清单", src.ID), 1, 0)
	requireP0(t, err)
	if _, err = s.RelatedReport(ctx, src.ProjectID, consumer.ID, 0, src.ID); err == nil {
		t.Fatal("expected unavailable error before any report is published")
	}
	guide, err := s.ExplorationGraph(consumer.ID).ReportGuidance(ctx, consumer.Revision)
	requireP0(t, err)
	if !strings.Contains(guide, "unavailable") {
		t.Fatalf("expected unavailable warning in guidance, got %q", guide)
	}

	// README-only publication must not satisfy multi-delivery fallback.
	readme, err := s.PublishDomainArtifact(ctx, src.ProjectID, DomainArtifact{Task: &src.ID, Name: "readme", Path: "README.md"}, []byte("readme"))
	requireP0(t, err)
	if _, err = s.RelatedReport(ctx, src.ProjectID, consumer.ID, 0, src.ID); err == nil {
		t.Fatal("README-only publication must not satisfy RelatedReport")
	}

	// Publishing v1 and v2 of one report resolves unambiguously to v2.
	v1, err := s.PublishDomainArtifact(ctx, src.ProjectID, DomainArtifact{Task: &src.ID, Name: "final_report.md", Path: "final_report.md"}, []byte("v1 report"))
	requireP0(t, err)
	v2, err := s.PublishDomainArtifact(ctx, src.ProjectID, DomainArtifact{Task: &src.ID, Name: "final_report.md", Path: "final_report.md"}, []byte("v2 report"))
	requireP0(t, err)
	got, err := s.RelatedReport(ctx, src.ProjectID, consumer.ID, 0, src.ID)
	requireP0(t, err)
	if got.Version != v2.ID || got.Content != "v2 report" {
		t.Fatalf("expected v2 (%d), got %+v", v2.ID, got)
	}
	var refExists bool
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.domain_references WHERE project_id=$1 AND exploration_id=$2 AND artifact_id=$3)`, src.ProjectID, consumer.ID, v2.ID).Scan(&refExists))
	if !refExists {
		t.Fatal("expected domain_references entry for resolved publication")
	}
	guide, err = s.ExplorationGraph(consumer.ID).ReportGuidance(ctx, consumer.Revision)
	requireP0(t, err)
	if strings.Contains(guide, "unavailable") {
		t.Fatalf("unexpected unavailable warning after publishing report: %q", guide)
	}

	// Artifact read receipts alone satisfy prove_goal, ReportsCurrent (read-only), and settlement.
	artConsumer, err := s.CreateExploration(ctx, src.ProjectID, nil, "", fmt.Sprintf("参考任务#%d的报告，输出本期对比清单", src.ID), 1, 0)
	requireP0(t, err)
	ag := s.ExplorationGraph(artConsumer.ID)
	aGoal, aIntent := p0Claim(t, ctx, ag)
	ac := WithExecution(ctx, aIntent.Revision, aIntent.AttemptID)
	beforeFact, err := ag.RecordWorkerFact(ac, aIntent.ID, aIntent.Owner, map[string]any{"evidence": "before read"})
	requireP0(t, err)
	readmeRid, err := ag.BeginReceipt(ac, aIntent.ID, "domain_library")
	requireP0(t, err)
	requireP0(t, ag.FinishReceipt(ac, readmeRid, "ok", toolreceipt.Result{Target: fmt.Sprintf("artifact:%d", readme.ID), Digest: readme.Digest, Size: int64(readme.Size)}))
	readmeFact, err := ag.RecordWorkerFact(ac, aIntent.ID, aIntent.Owner, map[string]any{"evidence": "read readme", "receipt_ids": []int64{readmeRid}})
	requireP0(t, err)
	v2Rid, err := ag.BeginReceipt(ac, aIntent.ID, "domain_library")
	requireP0(t, err)
	requireP0(t, ag.FinishReceipt(ac, v2Rid, "ok", toolreceipt.Result{Target: fmt.Sprintf("artifact:%d", v2.ID), Digest: v2.Digest, Size: int64(v2.Size)}))
	afterFact, err := ag.RecordWorkerFact(ac, aIntent.ID, aIntent.Owner, map[string]any{"evidence": "read v2 report", "receipt_ids": []int64{v2Rid}})
	requireP0(t, err)
	requireP0(t, ag.SetIntentState(ac, aIntent.ID, []string{"running"}, "done", ""))
	if err = ag.ProveGoal(ctx, aGoal, []int64{beforeFact}, "too early"); AsProofGap(err) == nil {
		t.Fatalf("expected fact before read to fail, got %v", err)
	}
	if err = ag.ProveGoal(ctx, aGoal, []int64{readmeFact}, "readme only"); AsProofGap(err) == nil {
		t.Fatalf("expected README read to fail, got %v", err)
	}
	requireP0(t, ag.ProveGoal(ctx, aGoal, []int64{afterFact}, "verified via published artifact"))
	cur, err := ag.ReportsCurrent(ctx)
	requireP0(t, err)
	if !cur {
		t.Fatal("expected ReportsCurrent to succeed in read-only tx")
	}
	requireP0(t, s.SetExplorationStatus(ctx, artConsumer.ID, "achieved", "done"))

	// Withdrawing the published report invalidates both RelatedReport and ReportsCurrent.
	requireP0(t, s.WithdrawDomainArtifact(ctx, src.ProjectID, v2.ID))
	requireP0(t, s.WithdrawDomainArtifact(ctx, src.ProjectID, v1.ID))
	if _, err = s.RelatedReport(ctx, src.ProjectID, consumer.ID, 0, src.ID); err == nil {
		t.Fatal("expected error after withdrawing published report")
	}
	if cur, err = ag.ReportsCurrent(ctx); err == nil || cur {
		t.Fatalf("expected ReportsCurrent failure after withdrawal, got cur=%v err=%v", cur, err)
	}

	// Two distinct published reports stay ambiguous until summary names exactly one.
	_, err = s.PublishDomainArtifact(ctx, src.ProjectID, DomainArtifact{Task: &src.ID, Name: "scan_report.md", Path: "scan_report.md"}, []byte("scan"))
	requireP0(t, err)
	alt, err := s.PublishDomainArtifact(ctx, src.ProjectID, DomainArtifact{Task: &src.ID, Name: "final_report_2.md", Path: "final_report_2.md"}, []byte("final 2"))
	requireP0(t, err)
	if _, err = s.RelatedReport(ctx, src.ProjectID, consumer.ID, 0, src.ID); err == nil {
		t.Fatal("expected ambiguity error for two distinct published reports")
	}
	_, err = s.pool.ExecContext(ctx, `UPDATE public.explorations SET summary='see final_report_2.md' WHERE id=$1`, src.ID)
	requireP0(t, err)
	got, err = s.RelatedReport(ctx, src.ProjectID, consumer.ID, 0, src.ID)
	requireP0(t, err)
	if got.Version != alt.ID || got.Content != "final 2" {
		t.Fatalf("expected summary-disambiguated report %d, got %+v", alt.ID, got)
	}

	// Single-delivery report_index recovers from publication only when sha256 matches.
	single, err := s.CreateExploration(ctx, src.ProjectID, nil, "", "single report", 1, 0)
	requireP0(t, err)
	singleDir := filepath.Join(root, fmt.Sprint(single.ID))
	requireP0(t, os.Mkdir(singleDir, 0700))
	sg := s.ExplorationGraph(single.ID)
	sGoal, sIntent := p0Claim(t, ctx, sg)
	ssc := WithExecution(ctx, sIntent.Revision, sIntent.AttemptID)
	requireP0(t, os.WriteFile(filepath.Join(singleDir, "single.md"), []byte("single v1"), 0600))
	// A single-report completion index requires a successful write receipt.
	receipt, err := sg.BeginReceipt(ssc, sIntent.ID, "Write")
	requireP0(t, err)
	written := toolreceipt.Result{Target: "single.md"}
	written.Data([]byte("single v1"))
	requireP0(t, sg.FinishReceipt(ssc, receipt, "ok", written))
	sf, err := sg.RecordWorkerFact(ssc, sIntent.ID, sIntent.Owner, map[string]any{"evidence": "single", "delivery": "single.md"})
	requireP0(t, err)
	requireP0(t, sg.SetIntentState(ssc, sIntent.ID, []string{"running"}, "done", ""))
	requireP0(t, sg.ProveGoal(ctx, sGoal, []int64{sf}, "single"))
	requireP0(t, s.SetExplorationStatus(ctx, single.ID, "achieved", "single.md"))
	requireP0(t, os.Remove(filepath.Join(singleDir, "single.md")))

	singleConsumer, err := s.CreateExploration(ctx, src.ProjectID, nil, "", fmt.Sprintf("参考任务#%d的报告", single.ID), 1, 0)
	requireP0(t, err)
	if _, err = s.RelatedReport(ctx, src.ProjectID, singleConsumer.ID, 0, single.ID); err == nil {
		t.Fatal("expected error when local file missing and no publication exists")
	}
	_, err = s.PublishDomainArtifact(ctx, src.ProjectID, DomainArtifact{Task: &single.ID, Name: "single.md", Path: "single.md"}, []byte("wrong bytes"))
	requireP0(t, err)
	if _, err = s.RelatedReport(ctx, src.ProjectID, singleConsumer.ID, 0, single.ID); err == nil {
		t.Fatal("expected digest mismatch rejection for single-report publication")
	}
	matchPub, err := s.PublishDomainArtifact(ctx, src.ProjectID, DomainArtifact{Task: &single.ID, Name: "single.md", Path: "single.md"}, []byte("single v1"))
	requireP0(t, err)
	got, err = s.RelatedReport(ctx, src.ProjectID, singleConsumer.ID, 0, single.ID)
	requireP0(t, err)
	if got.Version != matchPub.ID || got.Content != "single v1" {
		t.Fatalf("expected matching publication recovery %d, got %+v", matchPub.ID, got)
	}
}
