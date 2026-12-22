package runstore

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestExtractionGrounding(t *testing.T) {
	in := ExtractionInput{Outcome: "achieved", Materials: []ExtractionMaterial{
		{Key: "E1", Kind: "fact", Text: "官网和仓库互链", Source: ExtractionSource{Kind: "fact", ID: 1}},
		{Key: "E2", Kind: "inferred", Text: "同名站点归属存疑", Source: ExtractionSource{Kind: "inferred", ID: 2}},
	}}
	proposal := ExtractionProposal{Keys: []string{"E1"}, Form: KnowledgeForm{Subject: "产品", Predicate: "官网", Body: "核对官网和仓库互链", Evidence: "官网和仓库互链"}}
	for _, mutate := range []func(*ExtractionProposal){
		func(p *ExtractionProposal) { p.Keys = nil },
		func(p *ExtractionProposal) { p.Keys = []string{"E3"} },
		func(p *ExtractionProposal) {
			p.Keys = []string{"E2"}
			p.Form.Evidence = "同名站点归属存疑"
			p.Form.Category = "warning"
		},
		func(p *ExtractionProposal) { p.Keys = []string{"E1", "E2"} },
		func(p *ExtractionProposal) { p.Form.Body = "Intent #575 完成" },
		func(p *ExtractionProposal) { p.Form.Body = "m1 = 7" },
		func(p *ExtractionProposal) { p.Form.Body = "Releases 不活跃时改用其他渠道作为主值" },
		func(p *ExtractionProposal) { p.Form.Body = "订阅价记 0 USD" },
		func(p *ExtractionProposal) { p.Form.Body = "开源产品本体免费" },
		func(p *ExtractionProposal) { p.Form.Body = "报告 /workspace/output.md" },
		func(p *ExtractionProposal) { p.Form.SourceTask = 7 },
		func(p *ExtractionProposal) { p.Form.Evidence = "没有出现在材料中的引文" },
	} {
		bad := proposal
		mutate(&bad)
		if _, _, err := in.prepare(bad, nil); !errors.Is(err, ErrKnowledge) {
			t.Fatal("accepted", bad)
		}
	}
	proposal.Keys = []string{"E1", "E2"}
	proposal.Form.Category = "warning"
	if _, refs, err := in.prepare(proposal, nil); err != nil || len(refs) != 2 {
		t.Fatal(err, refs)
	}
}

func TestExtractionMissingDoesNotMeanZero(t *testing.T) {
	for _, body := range []string{
		"日志统计缺一项按 0 计", "将缺失值默认填零", "未披露价格视为免费", "missing values default to zero", "unavailable observations = 0", "没有证据就记为零", "不要重复统计，缺一项按0计", "Never double count, missing defaults to zero",
	} {
		if !missingDefaultsToZero(body) {
			t.Fatal("unsafe default accepted", body)
		}
	}
	for _, body := range []string{
		"缺失分量不得按零计", "未核实的价格不能视为免费", "Do not treat missing values as zero", "经核实无更新的分量计零；未核实分量保留缺口", "不得将缺失数据按零计", "缺失值不等于0",
	} {
		if missingDefaultsToZero(body) {
			t.Fatal("safe rule rejected", body)
		}
	}
	in := ExtractionInput{Outcome: "achieved", Materials: []ExtractionMaterial{{Key: "E1", Kind: "research", ObservationStatus: "inaccessible", Text: "博客来源不可达，无法核实更新"}}}
	p := ExtractionProposal{Keys: []string{"E1"}, Form: KnowledgeForm{Subject: "Product", Predicate: "日志计数", Category: "convention", Body: "缺一项按 0 计", Evidence: "博客来源不可达"}}
	if !in.NeedsRefinement([]ExtractionProposal{p}) {
		t.Fatal("unsafe count must be refined")
	}
	if _, _, err := in.prepare(p, nil); !errors.Is(err, ErrKnowledge) {
		t.Fatal("unsafe count persisted", err)
	}
	p.Form.Body = "日志来源不可达，保留缺口，已核实的分量只能作为小计"
	if _, _, err := in.prepare(p, nil); err != nil {
		t.Fatal("safe gap rule rejected", err)
	}
	p.Form.Category = "fact"
	if _, _, err := in.prepare(p, nil); !errors.Is(err, ErrKnowledge) {
		t.Fatal("missing observation accepted as factual confirmation", err)
	}
}

func TestExtractionCrossTaskDedupAndMerge(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	enableTestRecall(t, ctx, s, project)
	form := KnowledgeForm{Kind: "product", Subject: "Acme", Predicate: "release count", Category: "convention", Body: "Acme counts official stable releases", Evidence: "official stable releases"}
	id, err := s.VerifyKnowledge(ctx, project, 0, form)
	requireP0(t, err)
	task, err := s.CreateExploration(ctx, project, nil, "", "Acme weekly", 1, 0)
	requireP0(t, err)
	_, err = s.ExplorationGraph(task.ID).AddNode(ctx, "fact", map[string]any{"summary": "Acme counts official stable releases and documentation updates separately", "evidence": "official stable releases; documentation updates"}, 0, "confirmed", "worker")
	requireP0(t, err)
	_, err = s.pool.ExecContext(ctx, `UPDATE public.explorations SET status='achieved' WHERE id=$1`, task.ID)
	requireP0(t, err)
	requireP0(t, s.QueueExtraction(ctx, project, task.ID))
	j, err := s.ClaimExtraction(ctx, time.Minute)
	requireP0(t, err)
	in, err := s.ExtractionInput(ctx, j, nil)
	requireP0(t, err)
	if len(in.References) != 1 || in.References[0].ID != id || !in.NeedsRefinement([]ExtractionProposal{{Form: form}}) {
		t.Fatal("existing memory not supplied to extractor", in.References)
	}
	newMethod := form
	newMethod.Predicate, newMethod.Body, newMethod.Evidence = "documentation count", "Acme counts documentation updates separately", "documentation updates"
	requireP0(t, s.CompleteExtraction(ctx, j, in, []ExtractionProposal{{Form: form, Keys: []string{"E1"}}, {Form: newMethod, Keys: []string{"E1"}}}, nil))
	status, err := s.ExtractionStatus(ctx, project, task.ID)
	requireP0(t, err)
	if status.Added != 1 {
		t.Fatal("exact repeated method or distinct metric mishandled", status)
	}
	var pending int64
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT id FROM public.knowledge_versions WHERE project_id=$1 AND state='pending'`, project).Scan(&pending))
	// A merge is a reviewer decision with preserved candidate provenance.
	if err = s.MergeKnowledgeCandidate(ctx, project, pending, pending); !errors.Is(err, ErrKnowledge) {
		t.Fatal(err)
	}
	newTarget, err := s.VerifyKnowledge(ctx, project, 0, newMethod)
	requireP0(t, err)
	requireP0(t, s.MergeKnowledgeCandidate(ctx, project, pending, newTarget))
	var state string
	var target int64
	var sources []byte
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT state,merged_into,extraction_sources FROM public.knowledge_versions WHERE id=$1`, pending).Scan(&state, &target, &sources))
	if state != "superseded" || target != newTarget || len(sources) == 0 {
		t.Fatal(state, target, string(sources))
	}
	if err = s.MergeKnowledgeCandidate(ctx, project, pending, newTarget); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
}

func TestExtractionHistory(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := OpenAegiss(ctx, dsn)
	check(err)
	defer s.Close()
	check(s.SetInitialPassword(ctx, []byte("fixture")))
	project, err := s.CreateProject(ctx, "Demo", "extract")
	check(err)
	p := project.ID
	task, err := s.CreateExploration(ctx, p, nil, "", "weekly", 1, 0)
	check(err)
	report := []byte("Check the official release log before counting. secret")
	digest := researchDigest(report)
	graph := s.ExplorationGraph(task.ID)
	id, err := graph.AddNode(ctx, "fact", map[string]any{"summary": "delivered", "evidence": "receipt", "delivery": "report.md", "delivery_sha256": digest}, 0, "confirmed", "worker")
	check(err)
	exec := func(q string, params ...any) { t.Helper(); _, err := pool.ExecContext(ctx, q, params...); check(err) }
	exec("UPDATE explorations SET status='achieved' WHERE id=$1", task.ID)
	exec(`INSERT INTO exploration_deliveries(exploration_id,revision,goal_id,fact_id,name,digest,content) VALUES($1,1,$2,$2,'report.md',$3,$4)`, task.ID, id, digest, report)
	exec(`INSERT INTO knowledge_versions(project_id,source_task,source_node,category,body,evidence,state) VALUES($1,$2,$3,'fact','delivered','receipt','pending')`, p, task.ID, id)
	if err = s.QueueExtraction(ctx, p, task.ID); !errors.Is(err, ErrMemoryDisabled) {
		t.Fatal(err)
	}
	settings := enableTestRecall(t, ctx, s, p)
	claim := func() *ExtractionJob {
		t.Helper()
		check(s.QueueExtraction(ctx, p, task.ID))
		j, err := s.ClaimExtraction(ctx, time.Minute)
		check(err)
		if j == nil {
			t.Fatal("missing job")
		}
		return j
	}
	j := claim()
	if next, err := s.ClaimExtraction(ctx, time.Minute); next != nil || err != nil {
		t.Fatal(next, err)
	}
	clean := func(v string) string { return strings.ReplaceAll(v, "secret", "masked") }
	in, err := s.ExtractionInput(ctx, j, clean)
	check(err)
	if len(in.Materials) != 1 || in.Materials[0].Kind != "report" || strings.Contains(in.Materials[0].Text, "secret") {
		t.Fatal(in)
	}
	drafts := []ExtractionProposal{{Form: KnowledgeForm{Category: "lesson", Subject: "Releases", Predicate: "counting", Body: "Count releases using the official release log.", Evidence: "official release log"}, Keys: []string{"E1"}}}
	check(s.CompleteExtraction(ctx, j, in, append(drafts, drafts...), clean))
	status, err := s.ExtractionStatus(ctx, p, task.ID)
	check(err)
	if status.Added != 1 || status.Legacy != 1 {
		t.Fatal(status)
	}
	n, err := s.ArchiveLegacyCopies(ctx, p, task.ID)
	check(err)
	if n != 1 {
		t.Fatal(n)
	}
	pending, err := s.Knowledge(ctx, p, KnowledgeQuery{Status: "pending"}, nil)
	check(err)
	var rows []struct {
		ID      int64
		Sources []ExtractionSource
	}
	check(json.Unmarshal(pending, &rows))
	if len(rows) != 1 || len(rows[0].Sources) != 1 || rows[0].Sources[0].Digest != digest {
		t.Fatal(string(pending))
	}
	form, err := s.ExtractionDraft(ctx, p, rows[0].ID)
	check(err)
	if form == nil || form.Subject != "Releases" {
		t.Fatal(form)
	}
	j = claim()
	if j.Fingerprint != in.Fingerprint() {
		t.Fatal("unstable fingerprint")
	}
	check(s.CloseKnowledge(ctx, p, rows[0].ID, true))
	drafts[0].Form.Body = "A rephrased version."
	check(s.CompleteExtraction(ctx, j, in, drafts, nil))
	status, err = s.ExtractionStatus(ctx, p, task.ID)
	check(err)
	if status.Added != 0 {
		t.Fatal("resurrected draft")
	}
	j = claim()
	settings.Recall = false
	_, err = s.SaveKnowledgeSettings(ctx, p, settings)
	check(err)
	if err = s.CompleteExtraction(ctx, j, in, nil, nil); !errors.Is(err, ErrAegissStale) {
		t.Fatal("late completion", err)
	}
}

func TestLiteralEvidence(t *testing.T) {
	for quote, want := range map[string]string{
		"bytedance/deer-flow、deerflow.tech": "bytedance/deer-flow",
		"仓库为未知站点":                           "",
		"github.com/not-there":              "",
		"另含 3 个移动端预发布":                      "移动端预发布",
	} {
		if got := literalEvidence(quote, []string{"官方仓库 bytedance/deer-flow，官网 deerflow.tech", "其中包含移动端预发布"}); got != want {
			t.Fatal(quote, got)
		}
	}
}

func TestExtractionResearchProvenance(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	enableTestRecall(t, ctx, s, p)
	_, _, task, err := s.CreateResearch(ctx, ResearchStart{ProjectID: p, Title: "weekly", Scope: m2Scope(1)})
	requireP0(t, err)
	receipts := m2Receipts(t, ctx, s, task, []string{"https://example.org/p1"})
	v := m2SubmitAccept(t, ctx, s, p, task, m2Snapshot(1, 1, receipts, func(snap *ResearchSnapshot) {
		snap.Products[0].Metrics[0].Conditions = "Exclude vendor fees"
	}))
	requireP0(t, s.QueueExtraction(ctx, p, task.ID))
	j, err := s.ClaimExtraction(ctx, time.Minute)
	requireP0(t, err)
	in, err := s.ExtractionInput(ctx, j, nil)
	requireP0(t, err)
	var key string
	for _, m := range in.Materials {
		if m.Kind == "research" && strings.Contains(m.Text, "Exclude vendor fees") {
			key = m.Key
		}
	}
	if key == "" {
		t.Fatal("missing structured conditions")
	}
	f := KnowledgeForm{Subject: "Product", Predicate: "Pricing", Body: "p1 (Example) excludes vendor fees", Evidence: "Exclude vendor fees", Category: "convention"}
	requireP0(t, s.CompleteExtraction(ctx, j, in, []ExtractionProposal{{Form: f, Keys: []string{key}}}, nil))
	var pending int64
	requireP0(t, s.pool.QueryRowContext(ctx, "SELECT id FROM knowledge_versions WHERE project_id=$1 AND state='pending'", p).Scan(&pending))
	draft, err := s.ExtractionDraft(ctx, p, pending)
	requireP0(t, err)
	if draft.Body != "Product · Example excludes vendor fees" {
		t.Fatal(draft)
	}
	id, err := s.VerifyKnowledge(ctx, p, pending, *draft)
	requireP0(t, err)
	_, err = s.pool.ExecContext(ctx, "UPDATE research_versions SET withdrawn_at=now() WHERE id=$1", v.ID)
	requireP0(t, err)
	var state string
	requireP0(t, s.pool.QueryRowContext(ctx, "SELECT status FROM knowledge_live WHERE id=$1", id).Scan(&state))
	if state != "invalid" {
		t.Fatal("withdrawn source still live", state)
	}
}

func TestExtractionResearchObservationStatuses(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	enableTestRecall(t, ctx, s, p)
	_, _, task, err := s.CreateResearch(ctx, ResearchStart{ProjectID: p, Title: "weekly", Scope: m2Scope(1)})
	requireP0(t, err)
	receipts := m2Receipts(t, ctx, s, task, []string{"https://example.org/p1"})
	m2SubmitAccept(t, ctx, s, p, task, m2Snapshot(1, 1, receipts, func(snap *ResearchSnapshot) {
		price := &snap.Products[0].Metrics[0]
		price.Status, price.Value = "zero", json.RawMessage("0")
		feature := &snap.Products[0].Metrics[1]
		feature.Required, feature.Status, feature.Value = false, "missing", nil
		feature.Reason = "Documentation source omitted"
		feature.Evidence = ResearchEvidence{}
	}))
	requireP0(t, s.QueueExtraction(ctx, p, task.ID))
	j, err := s.ClaimExtraction(ctx, time.Minute)
	requireP0(t, err)
	in, err := s.ExtractionInput(ctx, j, nil)
	requireP0(t, err)
	var zero, missing bool
	for _, m := range in.Materials {
		if m.Kind != "research" {
			continue
		}
		zero = zero || m.ObservationStatus == "zero"
		missing = missing || m.ObservationStatus == "missing" && strings.Contains(m.Text, "Documentation source omitted")
	}
	if !zero || !missing {
		t.Fatal("research material lost the distinction between zero and missing", in.Materials)
	}
}
