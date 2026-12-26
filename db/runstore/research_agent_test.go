package runstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func TestResearchAgentReceiptsGeneral(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	scope := ResearchScope{
		Objective:       "Find hedge pairs",
		DeliverableSpec: "Include URLs, YES/NO rules, prices and profits",
		RecordKey:       "pair_key",
		Sources: []ResearchSourceRef{
			{ID: "s1", URL: "https://example.org/p1", Kind: ResearchSourceKindWebpage, Required: true},
			{ID: "s2", URL: "https://example.org/p2", Kind: ResearchSourceKindWebpage, Required: true},
		},
	}
	_, _, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "general-agent", Scope: scope})
	requireP0(t, err)
	ids := m2Receipts(t, ctx, s, exp, []string{"https://example.org/p1", "https://example.org/p2"})
	hints, err := s.ResearchReceiptHints(ctx, project, exp.ID, scope, nil)
	requireP0(t, err)
	if len(hints) != 2 || hints[0].Source != "s2" {
		t.Fatal(hints)
	}

	// Missing s2 source check -> draft
	firstPayload := fmt.Appendf(nil, `{
		"headline": "Found 1 pair",
		"report_markdown": "# Report\n\nInitial findings",
		"records": [{"pair_key": "BTC|48000", "price": 0.95}],
		"evidence": {"receipt_ids": [%d]}
	}`, ids[0])
	first, val, err := s.SubmitAgentResearch(ctx, project, exp.ID, firstPayload, 0)
	requireP0(t, err)
	if val.OK || first.Status != "draft" || !strings.Contains(string(first.Validation), "required_source") {
		t.Fatal(val)
	}

	// Repair merges and supplies s2 receipt -> validated
	secondPayload := fmt.Appendf(nil, `{
		"evidence": {"receipt_ids": [%d, %d]}
	}`, ids[0], ids[1])
	second, val, err := s.SubmitAgentResearch(ctx, project, exp.ID, secondPayload, first.ID)
	requireP0(t, err)
	if !val.OK || second.Status != "validated" {
		t.Fatal(val)
	}
	var snap ResearchSnapshot
	requireP0(t, json.Unmarshal(second.Data, &snap))
	if snap.Template != ResearchTemplateGeneral || snap.SchemaVersion != 1 || snap.Headline != "Found 1 pair" || len(snap.Records) != 1 || len(snap.Checks) != 2 {
		t.Fatal(snap)
	}

	// Stale repair rejected
	if _, _, err = s.SubmitAgentResearch(ctx, project, exp.ID, secondPayload, first.ID); !errors.Is(err, ErrResearchConflict) {
		t.Fatal("stale repair", err)
	}

	// Workspace report_file and records_file loading
	root := t.TempDir()
	taskDir := filepath.Join(root, fmt.Sprint(exp.ID))
	requireP0(t, os.MkdirAll(taskDir, 0o755))
	requireP0(t, os.WriteFile(filepath.Join(taskDir, "report.md"), []byte("# File Report\n\nFrom disk."), 0o644))
	requireP0(t, os.WriteFile(filepath.Join(taskDir, "pairs.json"), []byte(`[{"pair_key":"ETH|2000","url":"https://polymarket.com/event/eth"}]`), 0o644))
	ctxWithDir := WithReportDirectory(ctx, root)
	filePayload := fmt.Appendf(nil, `{
		"headline": "Loaded from workspace",
		"report_file": "report.md",
		"records_file": "pairs.json",
		"evidence": {"receipt_ids": [%d, %d]}
	}`, ids[0], ids[1])
	third, val, err := s.SubmitAgentResearch(ctxWithDir, project, exp.ID, filePayload, 0)
	requireP0(t, err)
	if !val.OK || third.Status != "validated" || !strings.Contains(third.Report, "From disk.") {
		t.Fatal(val, third.Report)
	}
}

func TestResearchAgentRedirectAndToolReceipt(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	scope := ResearchScope{
		Objective: "Track prediction market spread",
		Sources:   []ResearchSourceRef{{ID: "s1", URL: "https://www.polymarket.com", Kind: ResearchSourceKindWebpage, Required: true}},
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
	requireP0(t, g.SetIntentState(attempt, n.ID, []string{"running"}, "done", "ok"))

	raw := fmt.Appendf(nil, `{
		"headline": "Redirect source verified",
		"report_markdown": "# Verified\n\nPolymarket accessible.",
		"checks": [{"source_id": "s1", "checked_at": "2026-12-25T10:00:00Z", "status": "ok", "receipt_id": %d}],
		"evidence": {"receipt_ids": [%d]}
	}`, fetchID, fetchID)
	version, val, err := s.SubmitAgentResearch(ctx, project, exp.ID, raw, 0)
	requireP0(t, err)
	if !val.OK || version.Status != "validated" {
		t.Fatal(val)
	}
}
