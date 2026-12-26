package runstore

import (
	"encoding/json"
	"testing"
)

func sampleGeneralSnapshot(headline, report string, records []map[string]any) ResearchSnapshot {
	return ResearchSnapshot{
		SchemaVersion:  1,
		Template:       ResearchTemplateGeneral,
		CollectedAt:    "2026-12-25T10:00:00Z",
		Headline:       headline,
		ReportMarkdown: report,
		Records:        records,
		Evidence:       ResearchEvidence{ReceiptIDs: []int64{1}, ExplorationID: 9, Revision: 1},
	}
}

func TestValidateResearchSnapshotGeneral(t *testing.T) {
	if _, err := decodeResearchSnapshot([]byte(`{`)); err == nil {
		t.Fatal("accepted invalid JSON")
	}
	scope := ResearchScope{Objective: "Find hedge pairs", RecordKey: "pair_key"}
	snap := sampleGeneralSnapshot("Found 2 pairs", "# Report\n\nDetails", []map[string]any{
		{"pair_key": "BTC|48000", "net_profit": 0.02},
		{"pair_key": "ETH|2000", "net_profit": 0.01},
	})
	if v := ValidateResearchSnapshot(snap, scope, snap.ReportMarkdown, 9, 1); !v.OK {
		t.Fatalf("expected valid snapshot, got %+v", v)
	}

	badSchema := snap
	badSchema.SchemaVersion = 2
	if ValidateResearchSnapshot(badSchema, scope, snap.ReportMarkdown, 9, 1).OK {
		t.Fatal("accepted bad schema version")
	}

	badTemplate := snap
	badTemplate.Template = "competitor_tracking_v1"
	if ValidateResearchSnapshot(badTemplate, scope, snap.ReportMarkdown, 9, 1).OK {
		t.Fatal("accepted legacy template")
	}

	noHeadline := snap
	noHeadline.Headline = "  "
	if ValidateResearchSnapshot(noHeadline, scope, snap.ReportMarkdown, 9, 1).OK {
		t.Fatal("accepted empty headline")
	}

	if ValidateResearchSnapshot(snap, scope, "", 9, 1).OK {
		t.Fatal("accepted empty report")
	}

	dup := sampleGeneralSnapshot("Dup", "# Report", []map[string]any{
		{"pair_key": "BTC|48000"},
		{"pair_key": "BTC|48000"},
	})
	if ValidateResearchSnapshot(dup, scope, dup.ReportMarkdown, 9, 1).OK {
		t.Fatal("accepted duplicate record key")
	}

	missingKey := sampleGeneralSnapshot("Missing key", "# Report", []map[string]any{
		{"title": "No key"},
	})
	if ValidateResearchSnapshot(missingKey, scope, missingKey.ReportMarkdown, 9, 1).OK {
		t.Fatal("accepted missing record key")
	}
}

func TestDiffResearchGenericRecords(t *testing.T) {
	oldSnap := sampleGeneralSnapshot("Period 1", "# P1", []map[string]any{
		{"pair_key": "BTC|48000", "title": "BTC 48k", "net_profit": 0.01},
		{"pair_key": "ETH|2000", "title": "ETH 2k", "net_profit": 0.02},
		{"pair_key": "SOL|100", "title": "SOL 100", "net_profit": 0.03},
	})
	newSnap := sampleGeneralSnapshot("Period 2", "# P2", []map[string]any{
		{"pair_key": "BTC|48000", "title": "BTC 48k", "net_profit": 0.04},
		{"pair_key": "ETH|2000", "title": "ETH 2k", "net_profit": 0.02},
		{"pair_key": "DOGE|0.5", "title": "DOGE 0.5", "net_profit": 0.01},
	})
	diff := DiffResearch(oldSnap, newSnap, 1, 2, "pair_key")
	again := DiffResearch(oldSnap, newSnap, 1, 2, "pair_key")
	a, _ := json.Marshal(diff)
	b, _ := json.Marshal(again)
	if string(a) != string(b) {
		t.Fatal("diff is not deterministic")
	}
	if diff.Summary.Added != 1 || diff.Summary.Changed != 1 || diff.Summary.Removed != 1 || diff.Summary.Unchanged != 1 {
		t.Fatalf("unexpected diff summary: %+v", diff.Summary)
	}
	if diff.Items[0].Kind != "added" || diff.Items[0].Key != "DOGE|0.5" {
		t.Fatalf("expected added first, got %+v", diff.Items[0])
	}
	if diff.Items[1].Kind != "changed" || diff.Items[1].Key != "BTC|48000" || len(diff.Items[1].FieldChanges) != 1 || diff.Items[1].FieldChanges[0].Field != "net_profit" {
		t.Fatalf("unexpected changed item: %+v", diff.Items[1])
	}
}

func TestRenderResearchReportPreservesAgentMarkdown(t *testing.T) {
	md := "# Custom Report\n\n- Pair link: https://polymarket.com/event/btc"
	snap := sampleGeneralSnapshot("Headline", md, nil)
	if got := RenderResearchReport(snap, md); got != md {
		t.Fatalf("expected verbatim report, got %q", got)
	}
	fallback := RenderResearchReport(sampleGeneralSnapshot("My Headline", "", []map[string]any{{"k": "v"}}), "")
	if fallback == "" {
		t.Fatal("expected non-empty fallback report")
	}
}
