package runstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func TestResearchAgentReceipts(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	scope := m2Scope(2)
	_, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "repair", Scope: scope})
	requireP0(t, err)
	ids := m2Receipts(t, ctx, s, exp, []string{"https://example.org/p1", "https://example.org/p2"})
	hints, err := s.ResearchReceiptHints(ctx, project, exp.ID, scope, nil)
	requireP0(t, err)
	if len(hints) != 2 || hints[0].Source != "src-p2" {
		t.Fatal(hints)
	}
	row := func(product int, id int64) []byte {
		return fmt.Appendf(nil, `{"products":[{"id":"p%d","metrics":[{"id":"price","status":"verified","value":5,"unit":"USD","evidence":{"receipt_ids":[%d]}},{"id":"feature","status":"verified","value":true,"evidence":{"receipt_ids":[%d]}}]}]}`, product, id, id)
	}
	first, val, err := s.SubmitAgentResearch(ctx, project, exp.ID, row(1, ids[0]), 0)
	requireP0(t, err)
	if val.OK || first.Status != "draft" || !strings.Contains(string(first.Validation), "incomplete_products") || !strings.Contains(string(first.Validation), "required_source") {
		t.Fatal(val)
	}
	second, val, err := s.SubmitAgentResearch(ctx, project, exp.ID, row(2, ids[1]), first.ID)
	requireP0(t, err)
	if !val.OK || second.Status != "validated" {
		t.Fatal(val)
	}
	var snap ResearchSnapshot
	requireP0(t, json.Unmarshal(second.Data, &snap))
	m := snap.Products[0].Metrics[1]
	if len(snap.Products) != 2 || snap.Products[0].Name != "Product p2" || m.Name != "Feature" || m.ValueType != "boolean" || m.Source.URL != scope.Sources[1].URL || len(snap.Checks) != 2 || snap.Template != ResearchTemplateV1 || snap.SchemaVersion != 1 {
		t.Fatal(snap)
	}
	at, err := time.Parse(time.RFC3339Nano, m.Source.CollectedAt)
	requireP0(t, err)
	if !at.Equal(hints[0].At) || snap.CollectedAt == "" {
		t.Fatal(snap)
	}
	if _, _, err = s.SubmitAgentResearch(ctx, project, exp.ID, row(2, ids[1]), first.ID); !errors.Is(err, ErrResearchConflict) {
		t.Fatal("stale repair", err)
	}
	_, _, other, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "other", Scope: m2Scope(1)})
	requireP0(t, err)
	if _, _, err = s.SubmitAgentResearch(ctx, project, other.ID, row(1, ids[0]), first.ID); !errors.Is(err, ErrResearchConflict) {
		t.Fatal("cross-task draft", err)
	}
	foreign, validation, err := s.SubmitAgentResearch(ctx, project, other.ID, row(1, ids[0]), 0)
	requireP0(t, err)
	if validation.OK || !strings.Contains(string(foreign.Validation), "invalid_receipt") || strings.Contains(string(foreign.Data), "https://example.org/p1") {
		t.Fatal(foreign)
	}
	wrong := strings.ReplaceAll(string(row(1, ids[1])), `"status"`, `"source":{"id":"src-p1"},"status"`)
	conflict, validation, err := s.SubmitAgentResearch(ctx, project, exp.ID, []byte(wrong), 0)
	requireP0(t, err)
	if validation.OK || !strings.Contains(string(conflict.Validation), "required_source") {
		t.Fatal(validation)
	}
}

func TestResearchAgentRedirectAndMetricReceipt(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	scope := ResearchScope{
		Products: []ResearchProductRef{{ID: "p1", Name: "Polymarket"}},
		Metrics:  []ResearchMetricRef{{ID: "price", Name: "Price"}},
		Sources:  []ResearchSourceRef{{ID: "s1", URL: "https://www.polymarket.com", Required: true}},
	}
	_, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "redirect", Scope: scope})
	requireP0(t, err)
	g := s.ExplorationGraph(exp.ID)
	_, err = g.AddNode(ctx, "intent", map[string]any{"summary": "collect"}, 0, "open", "planner")
	requireP0(t, err)
	n, err := g.ClaimNextIntent(ctx, "work#1")
	requireP0(t, err)
	attempt := WithExecution(ctx, n.Revision, n.AttemptID)
	ok := 200
	fetchID, err := g.BeginReceipt(attempt, n.ID, "WebFetch")
	requireP0(t, err)
	final, err := url.Parse("https://polymarket.com/")
	requireP0(t, err)
	request, err := url.Parse("https://www.polymarket.com")
	requireP0(t, err)
	fetch := toolreceipt.Result{Target: toolreceipt.URLTarget(final), RequestTarget: toolreceipt.URLTarget(request), HTTPStatus: &ok}
	fetch.Data([]byte("ok"))
	requireP0(t, g.FinishReceipt(attempt, fetchID, "ok", fetch))
	bashID, err := g.BeginReceipt(attempt, n.ID, "Bash")
	requireP0(t, err)
	bash := toolreceipt.Result{Target: toolreceipt.Hash([]byte("collect")), ExitCode: intPtr(0)}
	bash.Data([]byte("42"))
	requireP0(t, g.FinishReceipt(attempt, bashID, "ok", bash))
	requireP0(t, g.SetIntentState(attempt, n.ID, []string{"running"}, "done", "ok"))

	hints, err := s.ResearchReceiptHints(ctx, project, exp.ID, scope, nil)
	requireP0(t, err)
	found := false
	for _, h := range hints {
		if h.ID == fetchID && h.Source == "s1" {
			found = true
		}
	}
	if !found {
		t.Fatal(hints)
	}
	raw := fmt.Appendf(nil, `{"products":[{"id":"p1","metrics":[{"id":"price","status":"verified","value":5,"unit":"USD","source":{"id":"s1","url":"https://polymarket.com/"},"evidence":{"receipt_ids":[%d]}}]}],"checks":[{"source_id":"s1","checked_at":"2026-03-01T00:00:00Z","status":"ok","receipt_id":%d}]}`, bashID, fetchID)
	version, val, err := s.SubmitAgentResearch(ctx, project, exp.ID, raw, 0)
	requireP0(t, err)
	if !val.OK || version.Status != "validated" {
		t.Fatal(val)
	}
}

func TestResearchAgentNoFabrication(t *testing.T) {
	scope := m2Scope(1)
	snap := ResearchSnapshot{Products: []ResearchProduct{{ID: "p1", Metrics: []ResearchMetric{{ID: "price"}}}}}
	issues := completeResearchSnapshot(&snap, scope, nil)
	m := snap.Products[0].Metrics[0]
	if snap.CollectedAt != "" || m.Source.ID != "" || m.Status != "" || m.Value != nil || len(m.Evidence.ReceiptIDs) != 0 || len(issues) < 2 || ValidateResearchSnapshot(snap, 1, 1).OK {
		t.Fatal(snap, issues)
	}
	for _, value := range []string{"null", "{}{}", "{\"fake\":true}"} {
		if _, err := decodeResearchSnapshot([]byte(value)); err == nil {
			t.Fatal("invalid data accepted", value)
		}
	}
}

func TestResearchRepairRace(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	_, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "repair", Scope: m2Scope(1)})
	requireP0(t, err)
	if _, _, err = s.SubmitAgentResearch(WithExecution(ctx, exp.Revision+1, 0), project, exp.ID, []byte("{}"), 0); !errors.Is(err, ErrResearchConflict) {
		t.Fatal(err)
	}
	draft, _, err := s.SubmitAgentResearch(ctx, project, exp.ID, []byte("{}"), 0)
	requireP0(t, err)
	if _, err = s.AcceptResearchVersion(ctx, project, draft.ID); err == nil {
		t.Fatal("accepted draft")
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	requireP0(t, err)
	if err = scheduledOutcome(ctx, tx, exp.ID, false); err == nil {
		t.Fatal("invalid draft settled")
	}
	requireP0(t, tx.Rollback())
	out := make(chan error, 8)
	for range 8 {
		go func() {
			_, _, e := s.SubmitAgentResearch(ctx, project, exp.ID, []byte(`{"products":[{"id":"p1","metrics":[{"id":"price"}]}]}`), draft.ID)
			out <- e
		}()
	}
	successes := 0
	for range 8 {
		e := <-out
		if e == nil {
			successes++
		} else if !errors.Is(e, ErrResearchConflict) {
			t.Fatal(e)
		}
	}
	if successes != 1 {
		t.Fatal("expected one repair", successes)
	}
}
