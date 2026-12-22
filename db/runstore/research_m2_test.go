package runstore

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func m2Store(t *testing.T) (context.Context, *AegissStore, int64, string) {
	t.Helper()
	ctx, dsn, _ := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	t.Cleanup(func() { s.Close() })
	requireP0(t, s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "m2", "m2")
	requireP0(t, err)
	return ctx, s, p.ID, dsn
}

func m2Scope(n int) ResearchScope {
	scope := ResearchScope{Metrics: []ResearchMetricRef{{ID: "price", Name: "Price"}, {ID: "feature", Name: "Feature"}}}
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("p%d", i)
		scope.Products = append(scope.Products, ResearchProductRef{ID: id, Name: "Product " + id})
		scope.Sources = append(scope.Sources, ResearchSourceRef{ID: "src-" + id, URL: "https://example.org/" + id, Required: true})
	}
	return scope
}

func m2Receipts(t *testing.T, ctx context.Context, s *AegissStore, exp *Exploration, urls []string) []int64 {
	t.Helper()
	if exp.Status == "paused" {
		_, err := s.pool.ExecContext(ctx, `UPDATE public.explorations SET status='open' WHERE id=$1`, exp.ID)
		requireP0(t, err)
		exp.Status = "open"
	}
	g := s.ExplorationGraph(exp.ID)
	_, err := g.AddNode(ctx, "goal", map[string]any{"summary": "collect"}, 0, "open", "planner")
	requireP0(t, err)
	_, err = g.AddNode(ctx, "intent", map[string]any{"summary": "fetch sources"}, 0, "open", "planner")
	requireP0(t, err)
	n, err := g.ClaimNextIntent(ctx, "work#1")
	requireP0(t, err)
	if n == nil {
		t.Fatal("missing claim")
	}
	attempt := WithExecution(ctx, n.Revision, n.AttemptID)
	var ids []int64
	ok := 200
	for _, raw := range urls {
		rid, err := g.BeginReceipt(attempt, n.ID, "WebFetch")
		requireP0(t, err)
		u, err := url.Parse(raw)
		requireP0(t, err)
		result := toolreceipt.Result{Target: toolreceipt.URLTarget(u), RequestTarget: toolreceipt.URLTarget(u), HTTPStatus: &ok}
		result.Data([]byte("ok"))
		requireP0(t, g.FinishReceipt(attempt, rid, "ok", result))
		ids = append(ids, rid)
	}
	requireP0(t, g.SetIntentState(attempt, n.ID, []string{"running"}, "done", "ok"))
	return ids
}

func m2Snapshot(period int, products int, receipts []int64, mutate func(*ResearchSnapshot)) ResearchSnapshot {
	snap := ResearchSnapshot{SchemaVersion: 1, Template: ResearchTemplateV1, PeriodNo: period, CollectedAt: "2026-03-01T00:00:00Z"}
	for i := 1; i <= products; i++ {
		id := fmt.Sprintf("p%d", i)
		price := sampleMetric("price", "Price", "verified", 10+i, true)
		price.Source.ID = "src-" + id
		price.Source.URL = "https://example.org/" + id
		feat := sampleMetric("feature", "Feature", "verified", 1, true)
		feat.ValueType = "text"
		feat.Value = []byte(`"available"`)
		feat.Unit, feat.Currency = "", ""
		feat.Source = price.Source
		price.Evidence.ExplorationID, price.Evidence.Revision, price.Evidence.AttemptID = 0, 0, 0
		feat.Evidence.ExplorationID, feat.Evidence.Revision, feat.Evidence.AttemptID = 0, 0, 0
		if i-1 < len(receipts) {
			price.Evidence.ReceiptIDs = []int64{receipts[i-1]}
			feat.Evidence.ReceiptIDs = []int64{receipts[i-1]}
		}
		snap.Products = append(snap.Products, ResearchProduct{ID: id, Name: "Product " + id, Metrics: []ResearchMetric{price, feat}})
		snap.Checks = append(snap.Checks, ResearchCheck{SourceID: "src-" + id, CheckedAt: "2026-03-01T00:00:00Z", Status: "ok", ReceiptID: receipts[min(i-1, len(receipts)-1)]})
	}
	if mutate != nil {
		mutate(&snap)
	}
	return snap
}

func m2SubmitAccept(t *testing.T, ctx context.Context, s *AegissStore, project int64, exp *Exploration, snap ResearchSnapshot) *ResearchVersion {
	t.Helper()
	raw, _ := json.Marshal(snap)
	v, val, err := s.SubmitResearch(ctx, project, exp.ID, raw)
	requireP0(t, err)
	if !val.OK {
		t.Fatalf("validation failed: %+v", val)
	}
	_, err = s.pool.ExecContext(ctx, `UPDATE public.explorations SET status='achieved' WHERE id=$1`, exp.ID)
	requireP0(t, err)
	accepted, err := s.AcceptResearchVersion(ctx, project, v.ID)
	requireP0(t, err)
	return accepted
}

func TestM2ThreePeriodResearch(t *testing.T) {
	ctx, s, project, dsn := m2Store(t)
	series, period, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "weekly competitors", Scope: m2Scope(5)})
	requireP0(t, err)
	urls := []string{}
	for i := 1; i <= 5; i++ {
		urls = append(urls, fmt.Sprintf("https://example.org/p%d", i))
	}
	receipts := m2Receipts(t, ctx, s, exp, urls)
	v1 := m2SubmitAccept(t, ctx, s, project, exp, m2Snapshot(1, 5, receipts, nil))
	if _, err = s.ConfirmResearchBaseline(ctx, project, series.ID, v1.ID, nil, "tester", "v1"); err != nil {
		t.Fatal(err)
	}

	series, period2, exp2, err := s.ContinueResearch(ctx, ResearchContinue{
		ProjectID: project, SeriesID: series.ID, VersionID: v1.ID, RequestKey: "period-2",
		AddProducts: []ResearchProductRef{{ID: "p6", Name: "Product p6"}}, ExtraRequirements: "add p6",
	})
	requireP0(t, err)
	if period2.PeriodNo != 2 || period2.FrozenDigest == "" {
		t.Fatal(period2)
	}
	frozen := append([]byte(nil), period2.FrozenInput...)
	urls2 := append(append([]string{}, urls...), "https://example.org/p6")
	receipts2 := m2Receipts(t, ctx, s, exp2, urls2)
	snap2 := m2Snapshot(2, 6, receipts2, func(s *ResearchSnapshot) {
		s.Products[1].Metrics[0].Value = []byte("13")
		s.Products[0].Metrics[0].Status = "inaccessible"
		s.Products[0].Metrics[0].Value = []byte("null")
		s.Products[0].Metrics[0].Reason = "source timeout"
		s.Products[0].Metrics[0].Source.Error = "timeout"
		s.Products[0].Metrics[0].Source.Verification = "failed"
		s.Checks[0].Status = "failed"
		s.Checks[0].Reason = "timeout"
	})
	raw, _ := json.Marshal(snap2)
	draft, val, err := s.SubmitResearch(ctx, project, exp2.ID, raw)
	requireP0(t, err)
	if val.OK {
		t.Fatal("required inaccessible source should block baseline")
	}
	_, err = s.pool.ExecContext(ctx, `UPDATE public.explorations SET status='achieved' WHERE id=$1`, exp2.ID)
	requireP0(t, err)
	if _, err = s.AcceptResearchVersion(ctx, project, draft.ID); err == nil {
		t.Fatal("accepted a version with required source gaps")
	}
	blocked, err := s.DiffResearchVersions(ctx, project, v1.ID, draft.ID)
	requireP0(t, err)
	foundGap := false
	for _, item := range blocked.Items {
		if item.ProductID == "p1" && item.Kind == "inaccessible" {
			foundGap = true
		}
	}
	if !foundGap {
		t.Fatalf("inaccessible source was not listed: %+v", blocked.Items)
	}
	cur, err := s.ResearchSeries(ctx, project, series.ID)
	requireP0(t, err)
	if cur.BaselineVersionID == nil || *cur.BaselineVersionID != v1.ID {
		t.Fatal("baseline moved before补证")
	}

	fixed := m2Snapshot(2, 6, receipts2, func(s *ResearchSnapshot) {
		s.Products[1].Metrics[0].Value = []byte("13")
	})
	v2 := m2SubmitAccept(t, ctx, s, project, exp2, fixed)
	prev := v1.ID
	if _, err = s.ConfirmResearchBaseline(ctx, project, series.ID, v2.ID, &prev, "tester", "v2"); err != nil {
		t.Fatal(err)
	}
	diff, err := s.DiffResearchVersions(ctx, project, v1.ID, v2.ID)
	requireP0(t, err)
	if diff.Summary.Added == 0 || diff.Summary.Changed == 0 {
		t.Fatalf("expected added product and price change: %+v", diff.Summary)
	}

	_, period3, exp3, err := s.ContinueResearch(ctx, ResearchContinue{ProjectID: project, SeriesID: series.ID, VersionID: v2.ID, RequestKey: "period-3"})
	requireP0(t, err)
	_, again, expAgain, err := s.ContinueResearch(ctx, ResearchContinue{ProjectID: project, SeriesID: series.ID, VersionID: v2.ID, RequestKey: "period-3"})
	requireP0(t, err)
	if again.ID != period3.ID || expAgain.ID != exp3.ID {
		t.Fatal("duplicate continue created another period")
	}
	receipts3 := m2Receipts(t, ctx, s, exp3, urls2)
	same := m2Snapshot(3, 6, receipts3, func(s *ResearchSnapshot) {
		s.Products[1].Metrics[0].Value = []byte("13")
	})
	v3 := m2SubmitAccept(t, ctx, s, project, exp3, same)
	unchanged, err := s.DiffResearchVersions(ctx, project, v2.ID, v3.ID)
	requireP0(t, err)
	if unchanged.Summary.Unchanged == 0 || unchanged.Summary.Unverified != 0 {
		t.Fatalf("expected verified no-change report: %+v", unchanged.Summary)
	}
	if len(unchanged.Checks) == 0 {
		t.Fatal("no-change period lost current check records")
	}
	keptDigest := v2.Digest
	keptData := append([]byte(nil), v2.Data...)
	stale := m2Snapshot(3, 6, receipts2, nil) // old receipts
	raw, _ = json.Marshal(stale)
	_, staleVal, err := s.SubmitResearch(ctx, project, exp3.ID, raw)
	requireP0(t, err)
	if staleVal.OK {
		t.Fatal("old receipts satisfied current period")
	}
	againV2, err := s.ResearchVersion(ctx, project, v2.ID)
	requireP0(t, err)
	if againV2.Digest != keptDigest || string(againV2.Data) != string(keptData) {
		t.Fatal("later period mutated an accepted snapshot")
	}

	reopened, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	defer reopened.Close()
	kept, err := reopened.ResearchPeriods(ctx, project, series.ID)
	requireP0(t, err)
	if len(kept) != 3 || kept[1].FrozenDigest != period2.FrozenDigest {
		t.Fatalf("restart lost frozen input: %+v", kept)
	}
	_ = period
	_ = frozen
}

func TestM2BaselineConcurrencyAndReject(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	series, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "race", Scope: m2Scope(1)})
	requireP0(t, err)
	receipts := m2Receipts(t, ctx, s, exp, []string{"https://example.org/p1"})
	v1 := m2SubmitAccept(t, ctx, s, project, exp, m2Snapshot(1, 1, receipts, nil))
	_, err = s.ConfirmResearchBaseline(ctx, project, series.ID, v1.ID, nil, "tester", "")
	requireP0(t, err)

	_, _, a, err := s.ContinueResearch(ctx, ResearchContinue{ProjectID: project, VersionID: v1.ID, RequestKey: "a"})
	requireP0(t, err)
	_, _, b, err := s.ContinueResearch(ctx, ResearchContinue{ProjectID: project, VersionID: v1.ID, RequestKey: "b"})
	requireP0(t, err)
	va := m2SubmitAccept(t, ctx, s, project, a, m2Snapshot(2, 1, m2Receipts(t, ctx, s, a, []string{"https://example.org/p1"}), nil))
	vb := m2SubmitAccept(t, ctx, s, project, b, m2Snapshot(3, 1, m2Receipts(t, ctx, s, b, []string{"https://example.org/p1"}), nil))
	prev := v1.ID
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := s.ConfirmResearchBaseline(ctx, project, series.ID, va.ID, &prev, "a", "")
		errs <- err
	}()
	go func() {
		defer wg.Done()
		_, err := s.ConfirmResearchBaseline(ctx, project, series.ID, vb.ID, &prev, "b", "")
		errs <- err
	}()
	wg.Wait()
	close(errs)
	ok, conflict := 0, 0
	for err := range errs {
		if err == nil {
			ok++
		} else {
			conflict++
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("concurrent confirm ok=%d conflict=%d", ok, conflict)
	}
	cur, err := s.ResearchSeries(ctx, project, series.ID)
	requireP0(t, err)
	winner := *cur.BaselineVersionID
	if _, err = s.ConfirmResearchBaseline(ctx, project, series.ID, winner, &prev, "again", ""); err != nil {
		t.Fatal("repeat confirm should be idempotent")
	}
	requireP0(t, s.RejectResearchBaseline(ctx, project, series.ID, va.ID+vb.ID-winner, "tester", "no", false))
	after, err := s.ResearchSeries(ctx, project, series.ID)
	requireP0(t, err)
	if *after.BaselineVersionID != winner {
		t.Fatal("reject changed baseline")
	}
}

func TestM2WithdrawAndCrossDomain(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	other, err := s.CreateProject(ctx, "other", "other")
	requireP0(t, err)
	series, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "iso", Scope: m2Scope(1)})
	requireP0(t, err)
	v1 := m2SubmitAccept(t, ctx, s, project, exp, m2Snapshot(1, 1, m2Receipts(t, ctx, s, exp, []string{"https://example.org/p1"}), nil))
	_, err = s.ConfirmResearchBaseline(ctx, project, series.ID, v1.ID, nil, "tester", "")
	requireP0(t, err)
	if _, err = s.ResearchVersion(ctx, other.ID, v1.ID); err == nil {
		t.Fatal("cross-domain version read")
	}
	_, period2, _, err := s.ContinueResearch(ctx, ResearchContinue{ProjectID: project, VersionID: v1.ID, RequestKey: "before-withdraw", Paused: true})
	requireP0(t, err)
	_, err = s.pool.ExecContext(ctx, `UPDATE public.research_versions SET status='withdrawn', withdrawn_at=clock_timestamp() WHERE id=$1`, v1.ID)
	requireP0(t, err)
	if err = s.RecheckResearchSource(ctx, project, period2.ID); err == nil {
		t.Fatal("started a period after its source was withdrawn")
	}
	if _, _, _, err = s.ContinueResearch(ctx, ResearchContinue{ProjectID: project, VersionID: v1.ID, RequestKey: "withdrawn"}); err == nil {
		t.Fatal("continued from withdrawn version")
	}
}

func TestM2ContinuePreview(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	series, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "preview", Scope: m2Scope(1)})
	requireP0(t, err)
	v1 := m2SubmitAccept(t, ctx, s, project, exp, m2Snapshot(1, 1, m2Receipts(t, ctx, s, exp, []string{"https://example.org/p1"}), nil))
	_, err = s.ConfirmResearchBaseline(ctx, project, series.ID, v1.ID, nil, "tester", "")
	requireP0(t, err)
	frozen, err := s.ContinuePreview(ctx, project, ResearchContinue{ProjectID: project, VersionID: v1.ID})
	requireP0(t, err)
	if frozen.SourceVersionID != v1.ID || frozen.PeriodNo != 2 || len(frozen.Scope.Products) != 1 {
		t.Fatalf("preview lost frozen input: %+v", frozen)
	}
}

func TestM2FailedReceiptAndRevision(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	_, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "receipts", Scope: m2Scope(1)})
	requireP0(t, err)
	g := s.ExplorationGraph(exp.ID)
	_, err = g.AddNode(ctx, "intent", map[string]any{"summary": "fetch"}, 0, "open", "planner")
	requireP0(t, err)
	n, err := g.ClaimNextIntent(ctx, "work#1")
	requireP0(t, err)
	attempt := WithExecution(ctx, n.Revision, n.AttemptID)
	rid, err := g.BeginReceipt(attempt, n.ID, "WebFetch")
	requireP0(t, err)
	u, _ := url.Parse("https://example.org/p1")
	code := 500
	requireP0(t, g.FinishReceipt(attempt, rid, "failed", toolreceipt.Result{Target: toolreceipt.URLTarget(u), HTTPStatus: &code}))
	requireP0(t, g.SetIntentState(attempt, n.ID, []string{"running"}, "done", "failed fetch"))
	raw, _ := json.Marshal(m2Snapshot(1, 1, []int64{rid}, nil))
	_, val, err := s.SubmitResearch(ctx, project, exp.ID, raw)
	requireP0(t, err)
	if val.OK {
		t.Fatal("failed receipt accepted")
	}
}

func TestM2KnowledgeFeedbackAndBackup(t *testing.T) {
	ctx, s, project, dsn := m2Store(t)
	kid, err := s.VerifyKnowledge(ctx, project, 0, KnowledgeForm{Kind: "concept", Subject: "Plan", Predicate: "price", Body: "10 USD", Evidence: "sheet", Category: "fact"})
	requireP0(t, err)
	series, period, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "kb", Scope: m2Scope(1)})
	requireP0(t, err)
	s.RecordRecallFeedback(ctx, project, kid, exp.ID, "context")
	if _, err = s.CiteKnowledge(ctx, KnowledgeFeedbackInput{ProjectID: project, VersionID: kid, ExplorationID: exp.ID, SeriesID: series.ID, PeriodID: period.ID, Conclusion: "price unchanged", FactID: 1}); err != nil {
		t.Fatal(err)
	}
	fb, err := s.RecordKnowledgeFeedback(ctx, KnowledgeFeedbackInput{ProjectID: project, VersionID: kid, Kind: "correction", Correction: "12 USD", Reason: "user fix", Operator: "tester", ExplorationID: exp.ID})
	requireP0(t, err)
	if fb.CandidateID == nil {
		t.Fatal("correction did not create a review candidate")
	}
	var state string
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT state FROM public.knowledge_versions WHERE id=$1`, kid).Scan(&state))
	if state != "verified" {
		t.Fatal("correction overwrote verified knowledge")
	}
	settings, err := s.KnowledgeSettings(ctx, project)
	requireP0(t, err)
	if settings.Recall {
		_, err = s.SaveKnowledgeSettings(ctx, project, KnowledgeSettings{Recall: false, Extract: false, Revision: settings.Revision})
		requireP0(t, err)
	}
	v1 := m2SubmitAccept(t, ctx, s, project, exp, m2Snapshot(1, 1, m2Receipts(t, ctx, s, exp, []string{"https://example.org/p1"}), nil))
	_, err = s.ConfirmResearchBaseline(ctx, project, series.ID, v1.ID, nil, "tester", "")
	requireP0(t, err)
	if _, _, _, err = s.ContinueResearch(ctx, ResearchContinue{ProjectID: project, VersionID: v1.ID, RequestKey: "explicit-after-recall-off"}); err != nil {
		t.Fatal("explicit continue should work with recall disabled")
	}
	_, target, _ := newAegissTestDatabase(t)
	err = ReadRecovery(ctx, dsn, project, func(c RecoveryCatalog, read func(string, func([]byte) error) error) error {
		return RestoreRecovery(ctx, target, c, "m2", func(load func(string, []json.RawMessage) error) error {
			for _, table := range c.Tables {
				if err := read(table, func(row []byte) error { return load(table, []json.RawMessage{row}) }); err != nil {
					return err
				}
			}
			return nil
		}, func(BackupInventory) error { return nil })
	})
	requireP0(t, err)
	restored, err := OpenAegiss(ctx, target)
	requireP0(t, err)
	defer restored.Close()
	got, err := restored.ResearchSeries(ctx, project, series.ID)
	requireP0(t, err)
	if got.BaselineVersionID == nil || *got.BaselineVersionID != v1.ID {
		t.Fatal("backup lost baseline")
	}
	feedback, err := restored.KnowledgeFeedback(ctx, project, kid, 0)
	requireP0(t, err)
	if len(feedback) < 2 {
		t.Fatal("backup lost knowledge feedback")
	}
}

func TestM2LifecycleGuardsAndReceiptIsolation(t *testing.T) {
	ctx, s, project, dsn := m2Store(t)
	series, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "guards", Scope: m2Scope(1)})
	requireP0(t, err)
	receipts := m2Receipts(t, ctx, s, exp, []string{"https://example.org/p1"})
	raw, _ := json.Marshal(m2Snapshot(1, 1, receipts, nil))
	draft, val, err := s.SubmitResearch(ctx, project, exp.ID, raw)
	requireP0(t, err)
	if !val.OK {
		t.Fatalf("validation failed: %+v", val)
	}
	if _, err = s.ConfirmResearchBaseline(ctx, project, series.ID, draft.ID, nil, "tester", ""); err == nil {
		t.Fatal("unaccepted version became baseline")
	}
	_, err = s.pool.ExecContext(ctx, `UPDATE public.explorations SET status='cancelled' WHERE id=$1`, exp.ID)
	requireP0(t, err)
	if _, err = s.AcceptResearchVersion(ctx, project, draft.ID); err == nil {
		t.Fatal("cancelled task accepted a version")
	}
	_, err = s.pool.ExecContext(ctx, `UPDATE public.explorations SET status='failed' WHERE id=$1`, exp.ID)
	requireP0(t, err)
	if _, err = s.ConfirmResearchBaseline(ctx, project, series.ID, draft.ID, nil, "tester", ""); err == nil {
		t.Fatal("failed task version became baseline")
	}

	_, _, otherExp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "other-task", Scope: m2Scope(1)})
	requireP0(t, err)
	foreign := m2Snapshot(1, 1, receipts, nil)
	raw, _ = json.Marshal(foreign)
	_, foreignVal, err := s.SubmitResearch(ctx, project, otherExp.ID, raw)
	requireP0(t, err)
	if foreignVal.OK {
		t.Fatal("receipt from another task was accepted")
	}

	_, _, mismatchExp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "mismatch", Scope: m2Scope(1)})
	requireP0(t, err)
	mismatchReceipts := m2Receipts(t, ctx, s, mismatchExp, []string{"https://example.org/p1"})
	mismatch := m2Snapshot(1, 1, mismatchReceipts, func(snap *ResearchSnapshot) {
		snap.Products[0].Metrics[0].Source.URL = "https://example.org/other"
		snap.Products[0].Metrics[1].Source.URL = "https://example.org/other"
	})
	raw, _ = json.Marshal(mismatch)
	_, mismatchVal, err := s.SubmitResearch(ctx, project, mismatchExp.ID, raw)
	requireP0(t, err)
	if mismatchVal.OK {
		t.Fatal("mismatched source receipt was accepted")
	}

	_, _, reviseExp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "revise", Scope: m2Scope(1)})
	requireP0(t, err)
	oldReceipts := m2Receipts(t, ctx, s, reviseExp, []string{"https://example.org/p1"})
	goal := "revised goal"
	_, err = s.ReviseExploration(ctx, reviseExp.ID, ExplorationEdit{Expected: reviseExp.Revision, Goal: &goal})
	requireP0(t, err)
	raw, _ = json.Marshal(m2Snapshot(1, 1, oldReceipts, nil))
	_, reviseVal, err := s.SubmitResearch(ctx, project, reviseExp.ID, raw)
	requireP0(t, err)
	if reviseVal.OK {
		t.Fatal("old revision receipt was accepted")
	}

	series2, _, exp2, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "rework", Scope: m2Scope(1)})
	requireP0(t, err)
	v := m2SubmitAccept(t, ctx, s, project, exp2, m2Snapshot(1, 1, m2Receipts(t, ctx, s, exp2, []string{"https://example.org/p1"}), nil))
	_, err = s.ConfirmResearchBaseline(ctx, project, series2.ID, v.ID, nil, "tester", "")
	requireP0(t, err)
	_, _, nextExp, err := s.ContinueResearch(ctx, ResearchContinue{ProjectID: project, VersionID: v.ID, RequestKey: "rework-next"})
	requireP0(t, err)
	next := m2SubmitAccept(t, ctx, s, project, nextExp, m2Snapshot(2, 1, m2Receipts(t, ctx, s, nextExp, []string{"https://example.org/p1"}), nil))
	requireP0(t, s.RejectResearchBaseline(ctx, project, series2.ID, next.ID, "tester", "need more evidence", true))
	kept, err := s.ResearchSeries(ctx, project, series2.ID)
	requireP0(t, err)
	if kept.BaselineVersionID == nil || *kept.BaselineVersionID != v.ID {
		t.Fatal("rework changed the official baseline")
	}

	past := time.Now().Add(-time.Hour)
	kid, err := s.VerifyKnowledge(ctx, project, 0, KnowledgeForm{Kind: "concept", Subject: "Plan", Predicate: "price", Body: "10 USD", Evidence: "sheet", Category: "fact", ExpiresAt: &past})
	requireP0(t, err)
	if _, err = s.CiteKnowledge(ctx, KnowledgeFeedbackInput{ProjectID: project, VersionID: kid, ExplorationID: exp2.ID, Conclusion: "still 10"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RecordKnowledgeFeedback(ctx, KnowledgeFeedbackInput{ProjectID: project, VersionID: kid, Kind: "conflict", Reason: "new price 12", Operator: "tester"}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.KnowledgeFeedback(ctx, project, kid, 0)
	requireP0(t, err)
	kinds := map[string]bool{}
	for _, row := range rows {
		kinds[row.Kind] = true
	}
	if !kinds["cited"] || !kinds["expired"] || !kinds["conflict"] {
		t.Fatalf("missing knowledge events: %+v", kinds)
	}
	var pending int
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT count(*) FROM public.knowledge_versions WHERE project_id=$1 AND correction_of=$2 AND state='pending'`, project, kid).Scan(&pending))
	if pending == 0 {
		t.Fatal("conflict did not create a review candidate")
	}

	other, err := s.CreateProject(ctx, "keep", "keep")
	requireP0(t, err)
	_, _, keepExp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: other.ID, Title: "keep", Scope: m2Scope(1)})
	requireP0(t, err)
	_ = keepExp
	var leaked bool
	err = ReadRecovery(ctx, dsn, project, func(_ RecoveryCatalog, read func(string, func([]byte) error) error) error {
		return read("research_series", func(row []byte) error {
			if strings.Contains(string(row), `"title":"keep"`) || strings.Contains(string(row), `"title": "keep"`) {
				leaked = true
			}
			return nil
		})
	})
	requireP0(t, err)
	if leaked {
		t.Fatal("project backup included another domain")
	}

	_, err = s.pool.ExecContext(ctx, `UPDATE public.explorations SET status='cancelled' WHERE project_id=$1 AND status IN ('open','paused')`, project)
	requireP0(t, err)
	hooks := DeletionHooks{Stop: func(DeletionScope) error { return nil }, Stage: func(DeletionScope) error { return nil }}
	requireP0(t, s.DeleteProject(ctx, project, 0, hooks))
	var remain int
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT count(*) FROM public.research_series WHERE project_id=$1`, project).Scan(&remain))
	if remain != 0 {
		t.Fatal("deleted domain left research rows")
	}
}
