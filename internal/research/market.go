// Package research scores frozen, operator-supplied binary-market evidence.
// It performs no market requests or order operations.
package research

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

const unit int64 = 1_000_000
const maxBytes = 2 << 20

type Snapshot struct {
	Version       string      `json:"version"`
	AsOf          time.Time   `json:"as_of"`
	Decision      time.Time   `json:"decision_at"`
	MaxAgeSeconds int64       `json:"max_age_seconds"`
	Candidates    []Candidate `json:"candidates"`
}

type Candidate struct {
	Market           string    `json:"market_id"`
	Side             string    `json:"side"`
	RuleVersion      string    `json:"rule_version"`
	ResolutionSource string    `json:"resolution_source"`
	QuoteSource      string    `json:"quote_source"`
	EstimateSource   string    `json:"estimate_source"`
	QuoteAt          time.Time `json:"quote_at"`
	EstimateAt       time.Time `json:"estimate_at"`
	CloseAt          time.Time `json:"close_at"`
	Price            int64     `json:"price_micros"`
	Fee              *int64    `json:"fee_micros"`
	Depth            *int64    `json:"depth_shares"`
	Yes              int64     `json:"yes_probability_ppm"`
	Low              int64     `json:"yes_low_ppm"`
	High             int64     `json:"yes_high_ppm"`
}

type Pick struct {
	Candidate
	Rank            int    `json:"rank,omitempty"`
	Exclusion       string `json:"exclusion,omitempty"`
	Cost            int64  `json:"cost_micros,omitempty"`
	Probability     int64  `json:"probability_ppm,omitempty"`
	ProbabilityLow  int64  `json:"probability_low_ppm,omitempty"`
	ProbabilityHigh int64  `json:"probability_high_ppm,omitempty"`
	Net             int64  `json:"expected_net_micros,omitempty"`
	ROI             *Range `json:"roi_percent,omitempty"`
}
type Range struct {
	Point float64 `json:"point"`
	Low   float64 `json:"low"`
	High  float64 `json:"high"`
}
type Report struct {
	Version         int       `json:"schema_version"`
	Source          string    `json:"snapshot_sha256"`
	SnapshotVersion string    `json:"snapshot_version"`
	Decision        time.Time `json:"decision_at"`
	AsOf            time.Time `json:"as_of"`
	MaxAgeSeconds   int64     `json:"max_age_seconds"`
	Payout          int64     `json:"winning_payout_micros"`
	Picks           []Pick    `json:"candidates"`
}

func digest(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

func decode(raw []byte, value any) error {
	if len(raw) > maxBytes {
		return errors.New("research input exceeds limit")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(value); err != nil {
		return err
	}
	if !errors.Is(dec.Decode(new(any)), io.EOF) {
		return errors.New("invalid trailing market data")
	}
	return nil
}

func validText(v string, n int) bool {
	return len(v) <= n && strings.TrimSpace(v) != "" && !strings.ContainsRune(v, 0)
}

func Forecast(ctx context.Context, raw []byte) (Report, error) {
	var snap Snapshot
	if err := decode(raw, &snap); err != nil {
		return Report{}, err
	}
	if !validText(snap.Version, 160) || snap.AsOf.IsZero() || snap.Decision.IsZero() || snap.AsOf.After(snap.Decision) ||
		snap.MaxAgeSeconds < 1 || snap.MaxAgeSeconds > 7*24*3600 || len(snap.Candidates) > 500 {
		return Report{}, errors.New("invalid forecast snapshot clock or bounds")
	}
	result := Report{Version: 1, Source: digest(raw), SnapshotVersion: snap.Version, Decision: snap.Decision.UTC(), AsOf: snap.AsOf.UTC(),
		MaxAgeSeconds: snap.MaxAgeSeconds, Payout: unit, Picks: make([]Pick, 0, len(snap.Candidates))}
	seen := map[[2]string]bool{}
	for _, candidate := range snap.Candidates {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		key := [2]string{candidate.Market, candidate.Side}
		if seen[key] || !validText(candidate.Market, 160) || (candidate.Side != "YES" && candidate.Side != "NO") {
			return Report{}, errors.New("invalid or duplicate market direction")
		}
		seen[key] = true
		pick := Pick{Candidate: candidate}
		pick.Exclusion = assess(snap, candidate)
		if pick.Exclusion == "" {
			pick.Cost = candidate.Price + *candidate.Fee
			pick.Probability, pick.ProbabilityLow, pick.ProbabilityHigh = candidate.Yes, candidate.Low, candidate.High
			if candidate.Side == "NO" {
				pick.Probability, pick.ProbabilityLow, pick.ProbabilityHigh = unit-candidate.Yes, unit-candidate.High, unit-candidate.Low
			}
			pick.Net = pick.Probability - pick.Cost
			rate := func(prob int64) float64 { return float64(prob-pick.Cost) / float64(pick.Cost) * 100 }
			pick.ROI = &Range{Point: rate(pick.Probability), Low: rate(pick.ProbabilityLow), High: rate(pick.ProbabilityHigh)}
			if pick.Net <= 0 {
				pick.Exclusion = "nonpositive_expected_value"
			}
		}
		result.Picks = append(result.Picks, pick)
	}
	slices.SortStableFunc(result.Picks, func(a, b Pick) int {
		if (a.Exclusion == "") != (b.Exclusion == "") {
			if a.Exclusion == "" {
				return -1
			}
			return 1
		}
		if a.Exclusion == "" {
			// Compare expected return exactly by cross-multiplication.
			delta := b.Net*a.Cost - a.Net*b.Cost
			if delta > 0 {
				return 1
			}
			if delta < 0 {
				return -1
			}
		}
		if order := strings.Compare(a.Market, b.Market); order != 0 {
			return order
		}
		return strings.Compare(a.Side, b.Side)
	})
	for i := range result.Picks {
		if result.Picks[i].Exclusion == "" {
			result.Picks[i].Rank = i + 1
		}
	}
	return result, nil
}

func assess(snapshot Snapshot, c Candidate) string {
	switch {
	case !validText(c.RuleVersion, 160) || !validText(c.ResolutionSource, 500) || c.CloseAt.IsZero() || !c.CloseAt.After(snapshot.Decision):
		return "ambiguous_or_closed_resolution"
	case !validText(c.QuoteSource, 500) || !validText(c.EstimateSource, 500) || c.QuoteAt.IsZero() || c.EstimateAt.IsZero():
		return "missing_source"
	case c.QuoteAt.After(snapshot.AsOf) || c.EstimateAt.After(snapshot.AsOf):
		return "future_evidence"
	case snapshot.Decision.Sub(c.QuoteAt) > time.Duration(snapshot.MaxAgeSeconds)*time.Second ||
		snapshot.Decision.Sub(c.EstimateAt) > time.Duration(snapshot.MaxAgeSeconds)*time.Second:
		return "stale_evidence"
	case c.Depth == nil || *c.Depth < 1:
		return "missing_executable_depth"
	case c.Fee == nil || *c.Fee < 0 || *c.Fee >= unit || c.Price <= 0 || c.Price > unit || c.Price+*c.Fee >= unit:
		return "invalid_cost_or_fee"
	case c.Low < 0 || c.Low > c.Yes || c.Yes > c.High || c.High > unit:
		return "invalid_probability_interval"
	}
	return ""
}

type OutcomeSnapshot struct {
	Version  string    `json:"version"`
	AsOf     time.Time `json:"as_of"`
	Outcomes []Outcome `json:"outcomes"`
}
type Outcome struct {
	Market      string    `json:"market_id"`
	RuleVersion string    `json:"rule_version"`
	Winner      string    `json:"winner"`
	ResolvedAt  time.Time `json:"resolved_at"`
	Source      string    `json:"source"`
}
type Scored struct {
	Market      string  `json:"market_id"`
	Side        string  `json:"side"`
	Probability int64   `json:"probability_ppm"`
	Outcome     Outcome `json:"outcome"`
	Brier       float64 `json:"brier"`
	RealizedNet int64   `json:"realized_net_micros"`
}
type Calibration struct {
	Lower        int64   `json:"lower_ppm"`
	Upper        int64   `json:"upper_ppm"`
	Count        int     `json:"count"`
	MeanForecast float64 `json:"mean_forecast"`
	ObservedRate float64 `json:"observed_rate"`
}
type Scorecard struct {
	Version     int           `json:"schema_version"`
	ForecastSHA string        `json:"forecast_sha256"`
	Source      string        `json:"settlement_sha256"`
	AsOf        time.Time     `json:"settlement_as_of"`
	ForecastAt  time.Time     `json:"forecast_at"`
	Count       int           `json:"sample_count"`
	Brier       *float64      `json:"mean_brier,omitempty"`
	Rows        []Scored      `json:"scored"`
	Pending     int           `json:"pending_or_unverifiable"`
	Calibration []Calibration `json:"calibration"`
}

func ReplaySettlement(ctx context.Context, frozen, raw []byte) (Scorecard, error) {
	report, err := Forecast(ctx, frozen)
	if err != nil {
		return Scorecard{}, err
	}
	reportBytes, err := ReportBytes(report)
	if err != nil {
		return Scorecard{}, err
	}
	var snapshot OutcomeSnapshot
	if err := decode(raw, &snapshot); err != nil {
		return Scorecard{}, err
	}
	if !validText(snapshot.Version, 160) || !snapshot.AsOf.After(report.Decision) || len(snapshot.Outcomes) > 500 {
		return Scorecard{}, errors.New("invalid settlement version or time")
	}
	found := map[string]Outcome{}
	for _, outcome := range snapshot.Outcomes {
		if !validText(outcome.Market, 160) || found[outcome.Market].Market != "" || outcome.ResolvedAt.After(snapshot.AsOf) {
			return Scorecard{}, errors.New("duplicate, invalid or future settlement")
		}
		found[outcome.Market] = outcome
	}
	result := Scorecard{Version: 1, ForecastSHA: digest(reportBytes), Source: digest(raw), AsOf: snapshot.AsOf.UTC(), ForecastAt: report.Decision,
		Rows: []Scored{}, Calibration: []Calibration{}}
	var total float64
	var bins [10]Calibration
	for _, pick := range report.Picks {
		if err := ctx.Err(); err != nil {
			return Scorecard{}, err
		}
		if pick.Rank == 0 {
			continue
		}
		outcome := found[pick.Market]
		if outcome.RuleVersion != pick.RuleVersion || !validText(outcome.Source, 500) || outcome.ResolvedAt.Before(pick.CloseAt) ||
			!outcome.ResolvedAt.After(report.Decision) || (outcome.Winner != "YES" && outcome.Winner != "NO") {
			result.Pending++
			continue
		}
		hit := float64(0)
		net := -pick.Cost
		if outcome.Winner == pick.Side {
			hit = 1
			net += unit
		}
		prob := float64(pick.Probability) / float64(unit)
		brier := (prob - hit) * (prob - hit)
		total += brier
		result.Rows = append(result.Rows, Scored{Market: pick.Market, Side: pick.Side, Probability: pick.Probability, Outcome: outcome, Brier: brier, RealizedNet: net})
		bin := min(9, pick.Probability/100_000)
		bins[bin].Count++
		bins[bin].MeanForecast += prob
		bins[bin].ObservedRate += hit
	}
	result.Count = len(result.Rows)
	if result.Count > 0 {
		mean := total / float64(result.Count)
		result.Brier = &mean
	}
	for i, bin := range bins {
		if bin.Count == 0 {
			continue
		}
		bin.Lower, bin.Upper = int64(i)*100_000, int64(i+1)*100_000
		bin.MeanForecast /= float64(bin.Count)
		bin.ObservedRate /= float64(bin.Count)
		result.Calibration = append(result.Calibration, bin)
	}
	return result, nil
}

func ReportBytes(value any) ([]byte, error) {
	raw, err := json.MarshalIndent(value, "", "  ")
	return append(raw, '\n'), err
}
