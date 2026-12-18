package objective

import (
	"testing"
	"time"
)

func TestCivilScheduleAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	spring := Schedule{Timezone: "America/New_York", At: "02:30", WindowMinutes: 60, Misfire: "latest"}
	next, err := spring.Next(time.Date(2026, time.March, 8, 0, 0, 0, 0, loc))
	if err != nil {
		t.Fatal(err)
	}
	local := next.In(loc)
	if local.Day() != 9 || local.Hour() != 2 || local.Minute() != 30 {
		t.Fatalf("nonexistent slot was not skipped: %v", local)
	}
	fall := Schedule{Timezone: "America/New_York", At: "01:30", WindowMinutes: 15, Misfire: "all"}
	first, err := fall.Next(time.Date(2026, time.November, 1, 0, 0, 0, 0, loc))
	if err != nil {
		t.Fatal(err)
	}
	second, err := fall.Next(first)
	if err != nil {
		t.Fatal(err)
	}
	if first.In(loc).Day() != 1 || second.In(loc).Day() != 2 {
		t.Fatalf("civil slot fired more than once: %v %v", first, second)
	}
	if !fall.Open(first.Add(14*time.Minute)) || fall.Open(first.Add(15*time.Minute)) {
		t.Fatal("invalid window boundary")
	}
}

func TestDatedAndOvernightWindows(t *testing.T) {
	day := Schedule{Date: "2027-01-04", EndDate: "2027-01-06", Timezone: "Asia/Shanghai", At: "23:30", WindowMinutes: 90, Misfire: "skip", PauseAtEnd: true}
	if !day.Valid() {
		t.Fatal("date schedule rejected")
	}
	start, err := day.Next(time.Time{})
	if err != nil || !start.Equal(time.Date(2027, 1, 4, 15, 30, 0, 0, time.UTC)) {
		t.Fatal(start, err)
	}
	end := day.End(start)
	if !end.Equal(time.Date(2027, 1, 5, 17, 0, 0, 0, time.UTC)) || day.Open(start.Add(-time.Second)) || !day.Open(end.Add(-time.Second)) || day.Open(end) {
		t.Fatal(end)
	}
	if _, err := day.Next(start); err != ErrFinished {
		t.Fatal(err)
	}
	day.EndDate = "2027-01-03"
	if day.Valid() {
		t.Fatal("end before start")
	}
	day.EndDate = ""
	day.Weekdays = []int{1}
	if day.Valid() {
		t.Fatal("mixed rules")
	}
	day.Date = ""
	if !day.Valid() || !day.Open(start.Add(time.Hour)) || day.Open(start.Add(90*time.Minute)) {
		t.Fatal("Monday window should cross midnight")
	}
}
