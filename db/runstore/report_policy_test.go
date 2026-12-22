package runstore

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func TestFrozenArtifactEvidence(t *testing.T) {
	t.Setenv("AEGISS_REPORT_POLICY", "")
	ctx, s, e := p0Task(t)
	a, err := s.PublishDomainArtifact(ctx, e.ProjectID, DomainArtifact{Task: &e.ID, Name: "guide", Path: "guide.md"}, []byte("instructions"))
	requireP0(t, err)
	other, err := s.PublishDomainArtifact(ctx, e.ProjectID, DomainArtifact{Task: &e.ID, Name: "guide", Path: "guide.md"}, []byte("instructions"))
	requireP0(t, err)
	request := fmt.Sprintf("请读取 source_task=%d 的发布成果 id=%d。生成本期报告，统计新增市场。", e.ID, a.ID)
	run, err := s.CreateExploration(ctx, e.ProjectID, nil, "", request, 1, 0)
	requireP0(t, err)
	g := s.ExplorationGraph(run.ID)
	goal, n := p0Claim(t, ctx, g)
	c := WithExecution(ctx, n.Revision, n.AttemptID)
	record := func(target string, bind bool) int64 {
		r, err := g.BeginReceipt(c, n.ID, "domain_library")
		requireP0(t, err)
		requireP0(t, g.FinishReceipt(c, r, "ok", toolreceipt.Result{Target: target, Digest: a.Digest, Size: int64(a.Size)}))
		payload := map[string]any{"evidence": "verified"}
		if bind {
			payload["receipt_ids"] = []int64{r}
		}
		f, err := g.RecordWorkerFact(c, n.ID, n.Owner, payload)
		requireP0(t, err)
		return f
	}
	wrong := record(fmt.Sprintf("artifact:%d", other.ID), true)
	report := record(fmt.Sprintf("task:%d", e.ID), true)
	loose := record(fmt.Sprintf("artifact:%d", a.ID), false)
	good := record(fmt.Sprintf("artifact:%d", a.ID), true)
	requireP0(t, g.SetIntentState(c, n.ID, []string{"running"}, "done", ""))
	prove := func(id int64) error { return g.ProveGoal(ctx, goal, []int64{id}, "checked") }
	for _, id := range []int64{wrong, report, loose} {
		err := prove(id)
		if gap := AsProofGap(err); gap == nil || gap.Code != "artifact_read_missing" {
			t.Fatalf("fact %d: %v", id, err)
		}
	}
	requireP0(t, prove(good))
	current, err := g.ReportsCurrent(ctx)
	requireP0(t, err)
	if !current {
		t.Fatal("valid artifact rejected")
	}
	requireP0(t, s.WithdrawDomainArtifact(ctx, e.ProjectID, a.ID))
	if err = s.SetExplorationStatus(ctx, run.ID, "achieved", "ok"); AsProofGap(err) == nil {
		t.Fatalf("withdrawal %v", err)
	}
}

func TestRequirementRevisionAndGoalScope(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	goal, n := p0Claim(t, ctx, g)
	c := WithExecution(ctx, n.Revision, n.AttemptID)
	f, err := g.RecordWorkerFact(c, n.ID, n.Owner, map[string]any{"evidence": "done"})
	requireP0(t, err)
	requireP0(t, g.SetIntentState(c, n.ID, []string{"running"}, "done", ""))
	res, err := s.ReviseExploration(ctx, e.ID, ExplorationEdit{Goals: []string{"读取任务#7的报告"}})
	requireP0(t, err)
	requireP0(t, g.ProveGoal(ctx, goal, []int64{f}, "first"))
	if gap := AsProofGap(g.ProveGoal(ctx, res.Goals[0], []int64{f}, "second")); gap == nil || gap.Goal != res.Goals[0] || gap.Code != "report_scope_unclear" {
		t.Fatal(gap)
	}
	next := "结合任务#7的报告，添加 SkyDive"
	_, err = s.ReviseExploration(ctx, e.ID, ExplorationEdit{Goal: &next})
	requireP0(t, err)
	var count int
	requireP0(t, s.pool.QueryRowContext(ctx, "SELECT count(*) FROM public.exploration_requirements WHERE exploration_id=$1", e.ID).Scan(&count))
	if count != 4 {
		t.Fatal("revision or scope overwritten", count)
	}
	var raw []byte
	requireP0(t, s.pool.QueryRowContext(ctx, "SELECT requirements FROM public.exploration_requirements WHERE exploration_id=$1 AND revision=2 AND goal_id=0", e.ID).Scan(&raw))
	var p reportRequirements
	requireP0(t, json.Unmarshal(raw, &p))
	if len(p.Groups) != 1 || !p.Groups[0].Extend || len(p.Groups[0].Items) != 1 || p.Groups[0].Items[0] != "SkyDive" {
		t.Fatal(p)
	}
}

func TestLegacyRequirementsShadow(t *testing.T) {
	ctx, s, e := p0Task(t)
	run, err := s.CreateExploration(ctx, e.ProjectID, nil, "", "请读取 source_task=1 的发布成果 id=42", 1, 0)
	requireP0(t, err)
	g := s.ExplorationGraph(run.ID)
	goal, n := p0Claim(t, ctx, g)
	c := WithExecution(ctx, n.Revision, n.AttemptID)
	f, err := g.RecordWorkerFact(c, n.ID, n.Owner, map[string]any{"evidence": "existing work"})
	requireP0(t, err)
	requireP0(t, g.SetIntentState(c, n.ID, []string{"running"}, "done", ""))
	_, err = s.pool.ExecContext(ctx, "DELETE FROM public.exploration_requirements WHERE exploration_id=$1", run.ID)
	requireP0(t, err)
	requireP0(t, g.ProveGoal(ctx, goal, []int64{f}, "prior contract"))
	requireP0(t, s.SetExplorationStatus(ctx, run.ID, "achieved", "done"))
}

func TestPolicyModeAndGuidance(t *testing.T) {
	ctx, s, e := p0Task(t)
	a, err := s.PublishDomainArtifact(ctx, e.ProjectID, DomainArtifact{Task: &e.ID, Path: "readme.md", Name: "guide"}, []byte("contents"))
	requireP0(t, err)
	job, err := s.CreateExploration(ctx, e.ProjectID, nil, "", fmt.Sprintf("Read artifact_id=%d", a.ID), 1, 0)
	requireP0(t, err)
	es := s.ExplorationGraph(job.ID)
	goal, n := p0Claim(t, ctx, es)
	c := WithExecution(ctx, n.Revision, n.AttemptID)
	f, err := es.RecordWorkerFact(c, n.ID, n.Owner, map[string]any{"evidence": "not an artifact read"})
	requireP0(t, err)
	requireP0(t, es.SetIntentState(c, n.ID, []string{"running"}, "done", ""))
	for _, mode := range []string{"enforce", "shadow", "compat", "enforce"} {
		t.Setenv("AEGISS_REPORT_POLICY", mode)
		guide, err := es.ReportGuidance(ctx, job.Revision)
		requireP0(t, err)
		strict := mode == "enforce"
		if (guide != "") != strict {
			t.Fatalf("guidance mismatch: %s %q", mode, guide)
		}
		err = es.ProveGoal(ctx, goal, []int64{f}, "tested")
		if (AsProofGap(err) != nil) != strict {
			t.Fatalf("%s: %v", mode, err)
		}
		if !strict {
			requireP0(t, err)
		}
	}
}
