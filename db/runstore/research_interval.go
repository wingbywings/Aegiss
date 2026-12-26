package runstore

import (
	"errors"
	"time"

	"github.com/wingbywings/Aegiss/internal/objective"
)

// Daily intervals preserve the wall clock; hourly intervals preserve elapsed time.
// A nil interval keeps the original single-weekday schedule.
type ResearchInterval struct {
	Unit  string `json:"unit"`
	Every int    `json:"every"`
	At    string `json:"at,omitempty"`
}

func (r ResearchInterval) valid() bool {
	if r.Every < 1 {
		return false
	}
	switch r.Unit {
	case "hours":
		return r.Every <= 87600 && r.At == ""
	case "days":
		_, err := time.Parse("15:04", r.At)
		return r.Every <= 3650 && len(r.At) == 5 && err == nil
	}
	return false
}

func initialResearchPlan(in ResearchStart) ResearchPlanConfig {
	sc := objective.Schedule{Timezone: in.DraftTimezone, WindowMinutes: 60, Misfire: "latest"}
	if in.Weekly != nil {
		sc.Weekdays = []int{in.Weekly.Weekday}
		sc.At = in.Weekly.At
	}
	baseline := "latest"
	if in.Scope.EffectiveContinuity() == ResearchContinuityIndependent {
		baseline = "none"
	}
	return ResearchPlanConfig{Template: ResearchTemplateGeneral, Schedule: sc, Interval: in.Interval, Approval: "manual", Baseline: baseline,
		Limits: ResearchLimits{Calls: 80, Tokens: 500000, Minutes: 60, Workers: 2, Concurrent: 1}}
}

func (c ResearchPlanConfig) validSchedule() bool {
	sc := c.Schedule
	if sc.Date != "" || sc.PauseAtEnd || sc.Misfire == "all" {
		return false
	}
	if c.Interval == nil {
		return len(sc.Weekdays) == 1 && sc.Valid()
	}
	if !c.Interval.valid() || len(sc.Weekdays) != 0 || sc.At != "" {
		return false
	}
	// Validate the same timezone, window and misfire rules as weekly schedules.
	sc.At = "00:00"
	return sc.Valid()
}

// Once enabled, advance from the previous persisted slot, never the wake-up time.
func (c ResearchPlanConfig) next(after time.Time) (time.Time, error) {
	sc, r := c.Schedule, c.Interval
	if r == nil {
		return sc.Next(after)
	}
	if r.Unit == "hours" {
		return after.UTC().Add(time.Duration(r.Every) * time.Hour), nil
	}
	loc, err := time.LoadLocation(sc.Timezone)
	if err != nil {
		return time.Time{}, err
	}
	y, m, d := after.In(loc).Date()
	date := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	sc.At = r.At
	for range 16 {
		date = date.AddDate(0, 0, r.Every)
		sc.Date = date.Format(time.DateOnly)
		slot, err := sc.Next(after)
		if !errors.Is(err, objective.ErrFinished) {
			return slot, err
		}
		// A nonexistent local time skips its slot without shifting subsequent dates.
	}
	return time.Time{}, ErrResearch
}
