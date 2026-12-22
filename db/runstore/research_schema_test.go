package runstore

import (
	"encoding/json"
	"testing"
	"time"
)

func sampleMetric(id, name, status string, value any, required bool) ResearchMetric {
	raw, _ := json.Marshal(value)
	if value == nil {
		raw = []byte("null")
	}
	return ResearchMetric{
		ID: id, Name: name, Value: raw, ValueType: "number", Unit: "USD", Currency: "USD", BillingPeriod: "month",
		Status: status, Required: required, Reason: map[bool]string{true: "", false: "gap"}[status == "verified" || status == "zero"],
		Source:   ResearchSource{ID: "src-" + id, URL: "https://example.org/" + id, CollectedAt: "2026-01-02T00:00:00Z", Verification: "verified"},
		Evidence: ResearchEvidence{ReceiptIDs: []int64{1}, ExplorationID: 9, Revision: 1, AttemptID: 3},
	}
}

func sampleSnapshot(products ...ResearchProduct) ResearchSnapshot {
	return ResearchSnapshot{SchemaVersion: 1, Template: ResearchTemplateV1, CollectedAt: "2026-01-02T00:00:00Z", Products: products}
}

func TestValidateResearchSnapshotRejectsBadInput(t *testing.T) {
	if _, err := decodeResearchSnapshot([]byte(`{`)); err == nil {
		t.Fatal("accepted invalid JSON")
	}
	snap := sampleSnapshot(ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{sampleMetric("price", "Price", "verified", 10, true)}})
	snap.SchemaVersion = 2
	if ValidateResearchSnapshot(snap, 9, 1).OK {
		t.Fatal("accepted incompatible schema")
	}
	snap.SchemaVersion = 1
	snap.Products[0].Metrics[0].ValueType = "money"
	if ValidateResearchSnapshot(snap, 9, 1).OK {
		t.Fatal("accepted illegal type")
	}
	snap.Products[0].Metrics[0] = sampleMetric("price", "Price", "verified", 10, true)
	snap.Products[0].Metrics[0].Unit = ""
	snap.Products[0].Metrics[0].Currency = ""
	if ValidateResearchSnapshot(snap, 9, 1).OK {
		t.Fatal("accepted missing unit")
	}
	snap.Products = append(snap.Products, snap.Products[0])
	if ValidateResearchSnapshot(snap, 9, 1).OK {
		t.Fatal("accepted duplicate product id")
	}
	big := make([]byte, maxResearchJSON+1)
	if _, err := decodeResearchSnapshot(big); err == nil {
		t.Fatal("accepted oversized input")
	}
	snap = sampleSnapshot(ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{sampleMetric("price", "Price", "verified", 10, true)}})
	snap.CollectedAt = "yesterday"
	if ValidateResearchSnapshot(snap, 9, 1).OK {
		t.Fatal("accepted invalid time")
	}
	snap = sampleSnapshot(ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{sampleMetric("price", "Price", "verified", 10, true)}})
	snap.Products[0].Metrics[0].Source.URL = "https://user:secret@example.org/price?token=abc"
	if ValidateResearchSnapshot(snap, 9, 1).OK {
		t.Fatal("accepted a source URL with credentials or query secrets")
	}
}

func TestValidateResearchSnapshotDistinguishesZeroAndMissing(t *testing.T) {
	zero := sampleMetric("price", "Price", "zero", 0, true)
	missing := sampleMetric("seats", "Seats", "missing", nil, true)
	missing.ValueType = "number"
	snap := sampleSnapshot(ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{zero, missing}})
	got := ValidateResearchSnapshot(snap, 9, 1)
	if got.OK {
		t.Fatal("missing required metric should block baseline")
	}
	filled := sampleMetric("seats", "Seats", "missing", 0, true)
	snap.Products[0].Metrics[1] = filled
	if ValidateResearchSnapshot(snap, 9, 1).OK {
		t.Fatal("missing status must not carry a filled zero")
	}
}

func TestDiffResearchRenameIncreaseZeroAndMissing(t *testing.T) {
	old := sampleSnapshot(
		ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{sampleMetric("price", "Price", "verified", 10, true), sampleMetric("free", "Free", "zero", 0, true)}},
		ResearchProduct{ID: "beta", Name: "Beta", Metrics: []ResearchMetric{sampleMetric("price", "Price", "verified", 8, true)}},
	)
	newerPrice := sampleMetric("price", "Monthly price", "verified", 12, true)
	missing := sampleMetric("price", "Price", "inaccessible", nil, true)
	missing.Source.Error = "timeout"
	next := sampleSnapshot(
		ResearchProduct{ID: "alpha", Name: "Alpha Plus", Metrics: []ResearchMetric{newerPrice, sampleMetric("free", "Free", "zero", 0, true)}},
		ResearchProduct{ID: "beta", Name: "Beta", Metrics: []ResearchMetric{missing}},
		ResearchProduct{ID: "gamma", Name: "Gamma", Metrics: []ResearchMetric{sampleMetric("price", "Price", "verified", 5, true)}},
	)
	diff := DiffResearch(old, next, 1, 2)
	again := DiffResearch(old, next, 1, 2)
	a, _ := json.Marshal(diff)
	b, _ := json.Marshal(again)
	if string(a) != string(b) {
		t.Fatal("diff is not deterministic")
	}
	kinds := map[string]string{}
	for _, item := range diff.Items {
		kinds[item.ProductID+"/"+item.MetricID+"/"+item.Kind] = item.Percent
		if item.Kind == "increase" && item.ProductID == "alpha" && item.Percent != "20" {
			t.Fatalf("percent = %s", item.Percent)
		}
		if item.Kind == "increase" && item.OldValue != nil && string(item.OldValue) == "0" && item.Percent != "" {
			t.Fatal("percent from zero old value")
		}
	}
	if _, ok := kinds["alpha//renamed"]; !ok {
		t.Fatalf("missing rename: %#v", kinds)
	}
	if _, ok := kinds["gamma//added"]; !ok {
		t.Fatal("missing added product")
	}
	if _, ok := kinds["beta/price/inaccessible"]; !ok {
		t.Fatal("inaccessible source was not preserved")
	}
	if diff.Summary.Unchanged == 0 {
		t.Fatal("expected an unchanged verified metric")
	}
}

func TestDiffResearchCaliberAndRemoval(t *testing.T) {
	oldM := sampleMetric("price", "Price", "verified", 10, true)
	newM := sampleMetric("price", "Price", "verified", 10, true)
	newM.Currency = "EUR"
	old := sampleSnapshot(ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{oldM}})
	next := sampleSnapshot(
		ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{newM}},
	)
	next.ScopeChanges = []ResearchScopeChange{{Kind: "removed", ProductID: "beta", Reason: "out of scope"}}
	diff := DiffResearch(old, next, 1, 2)
	found := false
	for _, item := range diff.Items {
		if item.Kind == "caliber" {
			found = true
			if item.Absolute != "" {
				t.Fatal("caliber change should not compute delta")
			}
			if len(item.CaliberChanges) != 1 {
				t.Fatalf("caliber_changes = %+v, want 1 item", item.CaliberChanges)
			}
			ch := item.CaliberChanges[0]
			if ch.Field != "currency" || ch.Old != "USD" || ch.New != "EUR" {
				t.Fatalf("unexpected caliber change: %+v", ch)
			}
			if !containsAll(item.Reason, "currency", "USD", "EUR") {
				t.Fatalf("unexpected caliber reason: %q", item.Reason)
			}
		}
	}
	if !found {
		t.Fatal("expected caliber change")
	}
}

func TestDiffResearchCaliberIgnoresWhitespace(t *testing.T) {
	oldM := sampleMetric("price", "Price", "verified", 10, true)
	oldM.Currency = "USD"
	oldM.CompareBasis = "近 7 天"
	newM := sampleMetric("price", "Price", "verified", 10, true)
	newM.Currency = " USD "
	newM.CompareBasis = "近  7  天"
	old := sampleSnapshot(ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{oldM}})
	next := sampleSnapshot(ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{newM}})
	diff := DiffResearch(old, next, 1, 2)
	if diff.Summary.Caliber != 0 {
		t.Fatalf("expected no caliber change for whitespace-only difference, got %+v", diff.Items)
	}
	if diff.Summary.Unchanged != 1 {
		t.Fatalf("expected unchanged metric, got summary %+v items %+v", diff.Summary, diff.Items)
	}
}

func TestInheritBaselineCaliber(t *testing.T) {
	baseM := sampleMetric("price", "Price", "verified", 10, true)
	baseM.Unit = "USD"
	baseM.Currency = "USD"
	baseM.BillingPeriod = "month"
	baseM.Conditions = "tax excluded"
	baseM.CompareBasis = "monthly snapshot"
	baseline := sampleSnapshot(ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{baseM}})

	curM := ResearchMetric{
		ID:            "price",
		Name:          "Price",
		Value:         []byte("12"),
		ValueType:     "number",
		Currency:      " EUR ",
		Status:        "verified",
		Required:      true,
		Source:        baseM.Source,
		Evidence:      baseM.Evidence,
	}
	cur := sampleSnapshot(ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{curM}})
	inheritBaselineCaliber(&cur, &baseline)
	got := cur.Products[0].Metrics[0]
	if got.Unit != "USD" || got.BillingPeriod != "month" || got.Conditions != "tax excluded" || got.CompareBasis != "monthly snapshot" {
		t.Fatalf("omitted caliber fields were not inherited: %+v", got)
	}
	if got.Currency != "EUR" {
		t.Fatalf("explicit currency = %q, want EUR", got.Currency)
	}
}

func TestDiffResearchRoundingIsStable(t *testing.T) {
	old := sampleSnapshot(ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{sampleMetric("price", "Price", "verified", 3, true)}})
	next := sampleSnapshot(ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{sampleMetric("price", "Price", "verified", 3.3333333, true)}})
	first := DiffResearch(old, next, 1, 2)
	second := DiffResearch(old, next, 1, 2)
	if len(first.Items) == 0 || first.Items[0].Percent != second.Items[0].Percent || first.Items[0].Absolute != second.Items[0].Absolute {
		t.Fatalf("rounding drifted: %+v vs %+v", first.Items, second.Items)
	}
	if first.Items[0].Kind != "increase" || first.Items[0].Percent == "" {
		t.Fatalf("expected stable increase: %+v", first.Items[0])
	}
}

func TestResearchReportUsesValidatedData(t *testing.T) {
	snap := sampleSnapshot(ResearchProduct{ID: "alpha", Name: "Alpha", Metrics: []ResearchMetric{sampleMetric("price", "Price", "verified", 10, true)}})
	snap.Checks = []ResearchCheck{{SourceID: "src-price", CheckedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), Status: "ok", ReceiptID: 7}}
	report := RenderResearchReport(snap, nil)
	if report == "" || !containsAll(report, "alpha", "src-price", "回执 #7") {
		t.Fatalf("report missing check records: %s", report)
	}
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !contains(s, p) {
			return false
		}
	}
	return true
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || (len(s) > 0 && (func() bool { return (stringIndex(s, sub) >= 0) })()))
}

func stringIndex(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
