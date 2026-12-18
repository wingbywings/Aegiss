package objective

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "time/tzdata"
)

var ErrFinished = errors.New("schedule ended")

type Schedule struct {
	Date          string `json:"date,omitempty"`
	EndDate       string `json:"end_date,omitempty"`
	PauseAtEnd    bool   `json:"pause_at_end,omitempty"`
	Timezone      string `json:"timezone"`
	At            string `json:"at"`
	Weekdays      []int  `json:"weekdays,omitempty"`
	WindowMinutes int    `json:"window_minutes,omitempty"`
	Misfire       string `json:"misfire,omitempty"`
}

func (s Schedule) clock() (*time.Location, int, int, error) {
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil || s.Timezone == "" || s.Timezone == "Local" || len(s.At) != 5 || s.At[2] != ':' {
		return nil, 0, 0, errors.New("an IANA timezone and HH:MM are required")
	}
	h, errH := strconv.Atoi(s.At[:2])
	m, errM := strconv.Atoi(s.At[3:])
	if errH != nil || errM != nil || strings.ContainsAny(s.At, "+-") || h < 0 || h > 23 || m < 0 || m > 59 {
		return nil, 0, 0, errors.New("invalid wall clock")
	}
	return loc, h, m, nil
}

func (s Schedule) Valid() bool {
	_, _, _, err := s.clock()
	if err != nil || s.WindowMinutes < 1 || s.WindowMinutes > 1440 || (s.Misfire != "latest" && s.Misfire != "all" && s.Misfire != "skip") {
		return false
	}
	if s.Date != "" {
		if len(s.Weekdays) > 0 {
			return false
		}
		if _, err := time.Parse(time.DateOnly, s.Date); err != nil {
			return false
		}
		if s.EndDate != "" {
			if _, err := time.Parse(time.DateOnly, s.EndDate); err != nil || s.EndDate < s.Date {
				return false
			}
		}
	} else if s.EndDate != "" {
		return false
	}
	seen := map[int]bool{}
	for _, day := range s.Weekdays {
		if day < 1 || day > 7 || seen[day] {
			return false
		}
		seen[day] = true
	}
	return true
}

func (s Schedule) candidate(day time.Time, loc *time.Location, h, m int) (time.Time, bool) {
	if s.Date != "" && day.Format(time.DateOnly) != s.Date {
		return time.Time{}, false
	}
	if len(s.Weekdays) > 0 && !slices.Contains(s.Weekdays, (int(day.Weekday())+6)%7+1) {
		return time.Time{}, false
	}
	slot := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, loc)
	// A nonexistent civil time is skipped. An ambiguous wall clock has one
	// deterministic occurrence, including when discovery happens after it.
	return slot.UTC(), slot.Day() == day.Day() && slot.Hour() == h && slot.Minute() == m
}

func (s Schedule) Next(after time.Time) (time.Time, error) {
	loc, h, m, err := s.clock()
	if err != nil {
		return time.Time{}, err
	}
	local := after.In(loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, loc)
	if s.Date != "" {
		day, err = time.ParseInLocation(time.DateOnly, s.Date, loc)
		if err != nil {
			return time.Time{}, err
		}
		if slot, ok := s.candidate(day, loc, h, m); ok && slot.After(after) {
			return slot, nil
		}
		return time.Time{}, ErrFinished
	}
	for i := 0; i < 16; i++ {
		if slot, ok := s.candidate(day.AddDate(0, 0, i), loc, h, m); ok && slot.After(after) {
			return slot, nil
		}
	}
	return time.Time{}, errors.New("no valid upcoming schedule slot")
}

func (s Schedule) End(start time.Time) time.Time {
	end := start.Add(time.Duration(s.WindowMinutes) * time.Minute)
	if s.EndDate != "" {
		loc, _, _, err := s.clock()
		if err != nil {
			return end
		}
		d, err := time.ParseInLocation(time.DateOnly, s.EndDate, loc)
		if err != nil {
			return end
		}
		clock := end.In(loc)
		end = time.Date(d.Year(), d.Month(), d.Day(), clock.Hour(), clock.Minute(), 0, 0, loc)
		if !end.After(start) {
			end = end.AddDate(0, 0, 1)
		}
	}
	return end
}
func (s Schedule) Open(now time.Time) bool {
	loc, h, m, err := s.clock()
	if err != nil {
		return false
	}
	local := now.In(loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, loc)
	if s.Date != "" {
		start, err := s.Next(time.Time{})
		return err == nil && !now.Before(start) && now.Before(s.End(start))
	}
	for _, offset := range []int{-1, 0} {
		if start, ok := s.candidate(day.AddDate(0, 0, offset), loc, h, m); ok &&
			!now.Before(start) && now.Before(start.Add(time.Duration(s.WindowMinutes)*time.Minute)) {
			return true
		}
	}
	return false
}
