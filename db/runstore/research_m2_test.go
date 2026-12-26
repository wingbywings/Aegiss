package runstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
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
	scope := ResearchScope{
		Objective:       "Track periodic findings",
		DeliverableSpec: "Markdown report and structured records",
		RecordKey:       "pair_key",
		AdvancementMode: ResearchAdvanceManual,
	}
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("p%d", i)
		scope.Sources = append(scope.Sources, ResearchSourceRef{ID: "src-" + id, URL: "https://example.org/" + id, Kind: ResearchSourceKindWebpage, Required: true})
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
	snap := ResearchSnapshot{
		SchemaVersion:  1,
		Template:       ResearchTemplateGeneral,
		PeriodNo:       period,
		CollectedAt:    "2026-03-01T00:00:00Z",
		Headline:       fmt.Sprintf("Period %d findings (%d items)", period, products),
		ReportMarkdown: fmt.Sprintf("# Period %d Report\n\nSummary for %d items.", period, products),
		Evidence:       ResearchEvidence{ReceiptIDs: receipts},
	}
	for i := 1; i <= products; i++ {
		id := fmt.Sprintf("p%d", i)
		snap.Records = append(snap.Records, map[string]any{
			"pair_key": id,
			"title":    "Item " + id,
			"price":    10 + i,
			"url":      "https://example.org/" + id,
		})
		if len(receipts) > 0 {
			snap.Checks = append(snap.Checks, ResearchCheck{SourceID: "src-" + id, CheckedAt: "2026-03-01T00:00:00Z", Status: "ok", ReceiptID: receipts[min(i-1, len(receipts)-1)]})
		}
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
	ctx, s, project, _ := m2Store(t)
	series, p1, e1, err := s.CreateResearch(ctx, ResearchStart{
		ProjectID:  project,
		Title:      "general-three-periods",
		Scope:      m2Scope(2),
		RequestKey: "p1",
	})
	requireP0(t, err)
	if p1.PeriodNo != 1 {
		t.Fatal(p1)
	}
	// Idempotent creation
	s2, p1b, e1b, err := s.CreateResearch(ctx, ResearchStart{
		ProjectID:  project,
		Title:      "general-three-periods",
		Scope:      m2Scope(2),
		RequestKey: "p1",
	})
	requireP0(t, err)
	if s2.ID != series.ID || p1b.ID != p1.ID || e1b.ID != e1.ID {
		t.Fatal("non-idempotent create")
	}

	r1 := m2Receipts(t, ctx, s, e1, []string{"https://example.org/p1", "https://example.org/p2"})
	v1 := m2SubmitAccept(t, ctx, s, project, e1, m2Snapshot(1, 2, r1, nil))
	updated, err := s.ConfirmResearchBaseline(ctx, project, series.ID, v1.ID, nil, "operator", "baseline 1")
	requireP0(t, err)
	if updated.BaselineVersionID == nil || *updated.BaselineVersionID != v1.ID {
		t.Fatal(updated)
	}

	// Continue period 2
	_, p2, e2, err := s.ContinueResearch(ctx, ResearchContinue{
		ProjectID:         project,
		SeriesID:          series.ID,
		VersionID:         v1.ID,
		ExtraRequirements: "check updates",
		RequestKey:        "p2",
	})
	requireP0(t, err)
	if p2.PeriodNo != 2 {
		t.Fatal(p2)
	}
	var frozen FrozenResearchInput
	requireP0(t, json.Unmarshal(p2.FrozenInput, &frozen))
	if frozen.SourceVersionID != v1.ID || len(frozen.Previous) == 0 || frozen.Scope.Objective == "" {
		t.Fatalf("unexpected frozen input: %s", string(p2.FrozenInput))
	}
	r2 := m2Receipts(t, ctx, s, e2, []string{"https://example.org/p1", "https://example.org/p2"})
	v2 := m2SubmitAccept(t, ctx, s, project, e2, m2Snapshot(2, 2, r2, func(snap *ResearchSnapshot) {
		snap.Records[0]["price"] = 99
		snap.Records = append(snap.Records, map[string]any{"pair_key": "p3", "title": "Item p3", "price": 5})
	}))
	diff, err := s.DiffResearchVersions(ctx, project, v1.ID, v2.ID)
	requireP0(t, err)
	if diff.Summary.Added != 1 || diff.Summary.Changed != 1 || diff.Summary.Unchanged != 1 {
		t.Fatalf("unexpected diff: %+v", diff.Summary)
	}

	// Auto-advance promotion test
	_, _, eAuto, err := s.CreateResearch(ctx, ResearchStart{
		ProjectID: project,
		Title:     "auto-advance",
		Scope: ResearchScope{
			Objective:       "Auto advancing study",
			AdvancementMode: ResearchAdvanceAuto,
			ContinuityMode:  ResearchContinuityCarryover,
		},
		DraftTimezone:   "UTC",
		Interval:        &ResearchInterval{Unit: "hours", Every: 6},
		EnableWhenReady: true,
	})
	requireP0(t, err)
	rawAuto, _ := json.Marshal(ResearchSnapshot{
		SchemaVersion:  1,
		Template:       ResearchTemplateGeneral,
		CollectedAt:    "2026-12-25T10:00:00Z",
		Headline:       "Auto result",
		ReportMarkdown: "# Auto Report\n\nDone.",
	})
	vAuto, valAuto, err := s.SubmitResearch(ctx, project, eAuto.ID, rawAuto)
	requireP0(t, err)
	if !valAuto.OK {
		t.Fatal(valAuto)
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	requireP0(t, err)
	defer tx.Rollback()
	requireP0(t, scheduledOutcome(ctx, tx, eAuto.ID, true))
	requireP0(t, tx.Commit())

	autoCheck, err := s.ResearchVersion(ctx, project, vAuto.ID)
	requireP0(t, err)
	if autoCheck.Status != "confirmed" {
		t.Fatalf("expected auto-promoted confirmed version, got %s", autoCheck.Status)
	}
}

func TestM2SourceCheckMismatch(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	_, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "mismatch", Scope: m2Scope(1)})
	requireP0(t, err)
	r := m2Receipts(t, ctx, s, exp, []string{"https://example.org/other"})
	snap := m2Snapshot(1, 1, r, nil)
	raw, _ := json.Marshal(snap)
	_, val, err := s.SubmitResearch(ctx, project, exp.ID, raw)
	requireP0(t, err)
	if val.OK {
		t.Fatal("expected mismatch validation failure")
	}
}

func TestM2WithdrawBlocksContinue(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	series, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "withdraw", Scope: m2Scope(1)})
	requireP0(t, err)
	r := m2Receipts(t, ctx, s, exp, []string{"https://example.org/p1"})
	v := m2SubmitAccept(t, ctx, s, project, exp, m2Snapshot(1, 1, r, nil))
	_, err = s.ConfirmResearchBaseline(ctx, project, series.ID, v.ID, nil, "operator", "")
	requireP0(t, err)
	_, err = s.pool.ExecContext(ctx, `UPDATE public.research_versions SET withdrawn_at=$2 WHERE id=$1`, v.ID, time.Now())
	requireP0(t, err)
	if _, _, _, err := s.ContinueResearch(ctx, ResearchContinue{ProjectID: project, SeriesID: series.ID, VersionID: v.ID}); !errors.Is(err, ErrResearchWithdrawn) {
		t.Fatalf("expected ErrResearchWithdrawn, got %v", err)
	}
}
