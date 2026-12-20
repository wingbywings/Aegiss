package execution

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

// Optional replay reads only these two files. Never open the live database,
// submit a model request or write to either original workspace.
func TestRelatedReportSkyDive(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(s.SetInitialPassword(ctx, []byte("test")))
	p, err := s.CreateProject(ctx, "AI智能机器人对比", "case-robots")
	check(err)
	other, err := s.CreateProject(ctx, "Other", "case-other")
	check(err)
	root := t.TempDir()
	parent := filepath.Join(root, "explorations")
	run := db.WithReportDirectory(ctx, parent)
	create := func(project int64, goal string) *db.Exploration {
		e, err := s.CreateExploration(ctx, project, nil, "", goal, 2, 0)
		check(err)
		check(os.MkdirAll(filepath.Join(parent, fmt.Sprint(e.ID)), 0700))
		return e
	}
	node := func(g *db.ExplorationStore, kind, state, summary string) int64 {
		id, err := g.AddNode(ctx, kind, map[string]any{"summary": summary, "evidence": "observed"}, 0, state, "test")
		check(err)
		return id
	}
	items := []string{"Grok Bot", "Muse", "Cue", "Dots", "Orca"}
	old := "# 智能机器人综合评定报告\n| 能力维度 | Grok Bot | Muse | Cue | Dots | Orca |\n|---|---|---|---|---|---|\n| 对话 | A | B | C | D | E |\n"
	wrong := "Figure 02, Tesla Optimus, Agility Digit, Unitree G1, Boston Dynamics Atlas, 1X NEO Gamma, OpenAI SkyDive"
	if base := os.Getenv("AEGISS_CASE_DIR"); base != "" {
		a, err := os.ReadFile(filepath.Join(base, "2/report.md"))
		check(err)
		b, err := os.ReadFile(filepath.Join(base, "4/final_robot_comparison_report.md"))
		check(err)
		old, wrong = string(a), string(b)
	}
	create(p.ID, "unrelated")
	prior := create(p.ID, "对比智能机器人的各项能力与订阅价格，给出综合评定报告\n- "+strings.Join(items, "\n- "))
	src := s.ExplorationGraph(prior.ID)
	name := filepath.Join(parent, fmt.Sprint(prior.ID), "report.md")
	check(os.WriteFile(name, []byte(old), 0600))
	check(src.AppendActivity(ctx, &db.Activity{Worker: "planner", Kind: "tool_result", Tool: "Write", Summary: "Created " + name + " (12286 bytes)"}))
	fact := node(src, "fact", "confirmed", "capabilities")
	check(src.Link(ctx, node(src, "intent", "done", "collect"), fact, db.RelYields))
	check(src.ProveGoal(ctx, node(src, "goal", "open", "report"), []int64{fact}, "report.md"))
	// Historic source with no report_index or published document.
	check(s.SetExplorationStatus(ctx, prior.ID, "achieved", "Same as goal#23 — report.md delivers the full assessment"))
	request := fmt.Sprintf("结合任务#%d的智能机器人对比任务的报告，新添加skydive机器人的评估", prior.ID)
	foreign := create(other.ID, request)
	current := create(p.ID, request)
	for _, e := range []*db.Exploration{foreign, create(p.ID, "no task reference")} {
		if _, err := s.RelatedReport(run, e.ProjectID, e.ID, 0, prior.ID); err == nil {
			t.Fatal("disclosed unlinked report")
		}
	}
	g := s.ExplorationGraph(current.ID)
	retrieve := node(g, "goal", "open", fmt.Sprintf("获取任务#%d的智能机器人对比报告", prior.ID))
	deliver := node(g, "goal", "open", "输出更新后的完整智能机器人对比报告（含SkyDive）")
	target := filepath.Join(parent, fmt.Sprint(current.ID))
	cfg := AssemblyConfig{Store: s, DataDir: root, ProjectID: p.ID, TaskID: current.ID, AgentRole: "planner", WorkDir: target}
	library := func(cfg AssemblyConfig) db.TaskReport {
		set, err := AssembleSessionTools(run, cfg)
		check(err)
		defer set.Cleanup()
		if !strings.Contains(set.DomainContext, "source_task") {
			t.Fatal("no source guidance")
		}
		r := callSession(t, run, set, target, "domain_library", map[string]any{"source_task": prior.ID})
		if r.IsError {
			t.Fatal(r.Flatten())
		}
		var data db.TaskReport
		check(json.Unmarshal([]byte(r.Flatten()), &data))
		if data.Content != old || !slices.Equal(data.Items, items) || len(data.Digest) != 64 {
			t.Fatalf("wrong report %v %d", data.Items, len(data.Content))
		}
		return data
	}
	// Replay the task #3 request shape through a claimed worker, including
	// the mixed parameters which used to be reported as workspace denials.
	alias := create(p.ID, fmt.Sprintf("请读取 source_task=%d 的发布成果，复用任务 #1 的程序", prior.ID))
	aliasGraph := s.ExplorationGraph(alias.ID)
	node(aliasGraph, "intent", "open", "verify published results")
	claim, err := aliasGraph.ClaimNextIntent(ctx, "work#1")
	check(err)
	if claim == nil {
		t.Fatal("no worker claim")
	}
	workerCtx := db.WithExecution(run, claim.Revision, claim.AttemptID)
	aliasDir := filepath.Join(parent, fmt.Sprint(alias.ID))
	aliasSet, err := AssembleSessionTools(workerCtx, AssemblyConfig{Store: s, DataDir: root, ProjectID: p.ID, TaskID: alias.ID, IntentID: claim.ID, AgentRole: "worker", WorkDir: aliasDir})
	check(err)
	defer aliasSet.Cleanup()
	guide, err := s.PublishDomainArtifact(ctx, p.ID, db.DomainArtifact{Name: "guide", Task: &prior.ID, Path: "README.md"}, []byte("published guide"))
	check(err)
	read := func(q map[string]any, expected string, failed bool) {
		t.Helper()
		result := callSession(t, workerCtx, aliasSet, aliasDir, "domain_library", q)
		if result.IsError != failed || !strings.Contains(result.Flatten(), expected) {
			t.Fatalf("lookup %v: %v", q, result.Flatten())
		}
	}
	read(map[string]any{"source_task": prior.ID, "id": guide.ID}, "library_invalid_arguments", true)
	read(map[string]any{"source_task": prior.ID}, "report.md", false)
	read(map[string]any{"id": guide.ID}, "published guide", false)
	read(map[string]any{"source_task": alias.ID}, "library_unauthorized", true)
	check(aliasGraph.SetIntentState(workerCtx, claim.ID, []string{"running"}, "done", ""))
	// The execution receipt guard rejects a stale attempt before the tool runs.
	read(map[string]any{"source_task": prior.ID}, "Receipt unavailable", true)
	if _, err := s.RelatedReport(workerCtx, p.ID, alias.ID, claim.ID, prior.ID); err != db.ErrReportUnauthorized {
		t.Fatalf("stale lookup: %v", err)
	}
	r := library(cfg)
	t.Logf("source #%d %s: %d bytes, sha256=%s, items=%v", prior.ID, r.Name, len(r.Content), r.Digest, r.Items)
	intent := node(g, "intent", "open", "extend")
	w, err := g.ClaimNextIntent(ctx, "work#2")
	check(err)
	if w == nil || w.ID != intent {
		t.Fatal("claim")
	}
	run = db.WithExecution(run, w.Revision, w.AttemptID)
	record := func(text string) int64 {
		payload := map[string]any{"summary": "compared", "evidence": "read report", "confidence": "observed"}
		if text != "" {
			check(os.WriteFile(filepath.Join(target, "updated.md"), []byte(text), 0600))
			payload["delivery"] = "updated.md"
		}
		id, err := g.RecordWorkerFact(run, intent, "work#2", payload)
		check(err)
		return id
	}
	fake := record("")
	cfg.AgentRole = "worker"
	cfg.IntentID = intent
	library(cfg)
	source := record("")
	bad := record(wrong)
	check(g.SetIntentState(run, intent, []string{"running"}, "done", ""))
	if err := g.ProveGoal(run, retrieve, []int64{fake}, "rebuilt missing report"); err == nil {
		t.Fatal("planner preview or later read counted as prior worker read")
	} else {
		t.Log(err)
	}
	check(g.ProveGoal(run, retrieve, []int64{source}, "retrieved original"))
	if err := g.ProveGoal(run, deliver, []int64{bad}, "replaced comparison set"); err == nil || !strings.Contains(err.Error(), "Grok Bot") {
		t.Fatalf("wrong rejection: %v", err)
	} else {
		t.Log(err)
	}
	// Force a stale goal state to exercise the independent settlement gate.
	check(g.UpdateGoalState(ctx, deliver, "met", "old assurance"))
	check(g.Link(ctx, bad, deliver, db.RelProves))
	if s.SetExplorationStatus(run, current.ID, "achieved", "wrong") == nil {
		t.Fatal("settled wrong report")
	}
	intent = node(g, "intent", "open", "repair")
	w, err = g.ClaimNextIntent(ctx, "work#2")
	check(err)
	if w == nil || w.ID != intent {
		t.Fatal("claim repair")
	}
	run = db.WithExecution(run, w.Revision, w.AttemptID)
	cfg.IntentID = intent
	library(cfg)
	good := old + "\n## SkyDive 补充评估\n| 产品 | 能力 | 订阅价格 |\n|---|---|---|\n| SkyDive | 语音操作 | 待核验 |\n"
	corrected := record(good)
	check(g.SetIntentState(run, intent, []string{"running"}, "done", ""))
	check(g.ProveGoal(run, deliver, []int64{corrected}, "extended original"))
	check(os.WriteFile(filepath.Join(target, "updated.md"), []byte(wrong), 0600))
	if s.SetExplorationStatus(run, current.ID, "achieved", "changed") == nil {
		t.Fatal("settled changed file")
	}
	check(os.WriteFile(filepath.Join(target, "updated.md"), []byte(good), 0600))
	check(s.SetExplorationStatus(run, current.ID, "achieved", "extended"))
	next := create(p.ID, fmt.Sprintf("任务#%d的报告", current.ID))
	out, err := s.RelatedReport(run, p.ID, next.ID, 0, current.ID)
	check(err)
	if out.Content != good {
		t.Fatal("indexed output mismatch")
	}
	check(os.WriteFile(filepath.Join(target, "updated.md"), []byte(wrong), 0600))
	if _, err := s.RelatedReport(run, p.ID, next.ID, 0, current.ID); err == nil {
		t.Fatal("served changed indexed file")
	}
	t.Log("accepted original five + SkyDive, rejected post-proof edit and stale index")
	check(os.Chtimes(name, prior.CreatedAt.Add(time.Hour), prior.CreatedAt.Add(time.Hour)))
	retry := create(p.ID, request)
	if _, err := s.RelatedReport(run, p.ID, retry.ID, 0, prior.ID); err == nil {
		t.Fatal("served changed legacy file")
	}
	pub, err := s.PublishDomainArtifact(ctx, p.ID, db.DomainArtifact{Task: &prior.ID, Path: "report.md", Name: "Original report"}, []byte(old))
	check(err)
	published, err := s.RelatedReport(run, p.ID, retry.ID, 0, prior.ID)
	check(err)
	if published.Version != pub.ID || published.Content != old {
		t.Fatal("publication fallback failed")
	}
	check(s.WithdrawDomainArtifact(ctx, p.ID, pub.ID))
	if _, err := s.RelatedReport(run, p.ID, retry.ID, 0, prior.ID); err == nil {
		t.Fatal("served withdrawn publication")
	}
}
