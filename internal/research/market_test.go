package research

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestDirectionalForecastAndEmptyCandidateSet(t *testing.T) {
	instant := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	fee, depth := int64(20_000), int64(1)
	snapshot := Snapshot{Version: "fixture", AsOf: instant, Decision: instant, MaxAgeSeconds: 60, Candidates: []Candidate{
		{Market: "binary", Side: "NO", RuleVersion: "v1", ResolutionSource: "fixture:result", QuoteSource: "fixture:ask", EstimateSource: "fixture:estimate",
			QuoteAt: instant, EstimateAt: instant, CloseAt: instant.Add(time.Hour), Price: 400_000, Fee: &fee, Depth: &depth, Yes: 540_000, Low: 460_000, High: 620_000},
	}}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	report, err := Forecast(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	pick := report.Picks[0]
	if pick.Rank != 1 || pick.Probability != 460_000 || pick.ProbabilityLow != 380_000 || pick.ProbabilityHigh != 540_000 || pick.Net != 40_000 {
		t.Fatalf("NO direction calculation: %+v", pick)
	}
	snapshot.Candidates = nil
	raw, err = json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	report, err = Forecast(context.Background(), raw)
	if err != nil || len(report.Picks) != 0 {
		t.Fatalf("empty set should still yield a report: %v %v", report, err)
	}
}
