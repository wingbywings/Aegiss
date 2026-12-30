package runstore

import (
	"errors"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/objective"
)

func testSchedulePlanConfig() ResearchPlanConfig {
	return ResearchPlanConfig{
		Template: ResearchTemplateGeneral,
		Baseline: "none",
		Approval: "manual",
		Schedule: objective.Schedule{
			Timezone:      "UTC",
			At:            "09:00",
			Weekdays:      []int{1},
			WindowMinutes: 60,
			Misfire:       "latest",
		},
		Limits: ResearchLimits{
			Calls:      80,
			Tokens:     500000,
			Workers:    2,
			Concurrent: 1,
			Minutes:    60,
		},
	}
}

func TestP15IntervalPreview(t *testing.T) {
	c := testSchedulePlanConfig()
	c.Schedule.Timezone = "America/New_York"
	c.Interval = &ResearchInterval{Unit: "days", Every: 1, At: "09:00"}
	start := time.Date(2026, 3, 6, 14, 0, 0, 0, time.UTC)
	if _, err := c.Preview(start); !errors.Is(err, ErrResearch) {
		t.Fatal("mixed schedules", err)
	}
	c.Schedule.At, c.Schedule.Weekdays = "", nil
	slots, err := c.Preview(start)
	requireP0(t, err)
	if slots[0].Hour() != 14 || slots[1].Hour() != 13 || slots[1].Sub(slots[0]) != 23*time.Hour {
		t.Fatal(slots)
	}
	c.Interval.At = "02:30"
	slots, err = c.Preview(start)
	requireP0(t, err)
	if slots[0].Day() != 7 || slots[1].Day() != 9 || slots[2].Day() != 10 {
		t.Fatal(slots)
	}
	start = time.Date(2026, 11, 1, 4, 30, 10, 0, time.UTC)
	c.Interval = &ResearchInterval{Unit: "hours", Every: 1}
	slots, err = c.Preview(start)
	requireP0(t, err)
	for i, slot := range slots {
		if !slot.Equal(start.Add(time.Duration(i+1) * time.Hour)) {
			t.Fatal(slots)
		}
	}
	for _, v := range []ResearchInterval{
		{Unit: "days", Every: 3},
		{Unit: "days", Every: 3651, At: "09:00"},
		{Unit: "days", Every: 2, At: "29:00"},
		{Unit: "hours", Every: 1, At: "09:00"},
		{Unit: "hours", Every: 87601},
		{Unit: "hours", Every: 0},
		{Unit: "minutes", Every: 15},
	} {
		c.Interval = &v
		if _, err := c.Preview(start); !errors.Is(err, ErrResearch) {
			t.Fatalf("accepted %#v", v)
		}
	}
}
