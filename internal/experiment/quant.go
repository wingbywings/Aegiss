// Package experiment preserves the JSON format of historical trial results.
package experiment

import "time"

type Strategy struct {
	Revision           string `json:"revision"`
	DependenciesSHA256 string `json:"dependencies_sha256"`
	ThresholdPPM       int64  `json:"threshold_ppm"`
	AllocationPPM      int64  `json:"allocation_ppm"`
	Direction          string `json:"direction"`
}

type Protocol struct {
	TrainingFrom       time.Time `json:"training_from"`
	ValidationFrom     time.Time `json:"validation_from"`
	HoldoutFrom        time.Time `json:"holdout_from"`
	EndBefore          time.Time `json:"end_before"`
	Seed               int64     `json:"seed"`
	FeePPM             *int64    `json:"fee_ppm"`
	SlippagePPM        *int64    `json:"slippage_ppm"`
	MaxDrawdownPPM     int64     `json:"max_drawdown_ppm"`
	MaxAllocationPPM   int64     `json:"max_allocation_ppm"`
	MinTrades          int       `json:"min_trades"`
	MinImprovementPPM  int64     `json:"min_improvement_ppm"`
	ReplayTolerancePPM int64     `json:"replay_tolerance_ppm"`
	MaxCandidates      int       `json:"max_candidates"`
	MaxReplays         int       `json:"max_replays"`
}

type Metrics struct {
	Trades      int   `json:"trades"`
	NetPPM      int64 `json:"net_ppm"`
	DrawdownPPM int64 `json:"drawdown_ppm"`
	FeePPM      int64 `json:"fee_ppm"`
	SlippagePPM int64 `json:"slippage_ppm"`
	TurnoverPPM int64 `json:"turnover_ppm"`
}

type Window struct {
	Baseline      Metrics `json:"baseline"`
	Candidate     Metrics `json:"candidate"`
	DeltaPPM      int64   `json:"delta_ppm"`
	LowerDeltaPPM int64   `json:"lower_delta_ppm"`
}

type Verdict struct {
	Eligible   bool   `json:"eligible"`
	Reason     string `json:"reason"`
	Training   Window `json:"training"`
	Validation Window `json:"validation"`
	Holdout    Window `json:"holdout"`
}
