package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/wingbywings/Aegiss/internal/objective"
)

const (
	ResearchTemplateGeneral = "general_v1"
)

var (
	ErrResearch          = errors.New("invalid research request")
	ErrResearchConflict  = errors.New("research baseline conflict")
	ErrResearchWithdrawn = errors.New("research source withdrawn")
)

type ResearchLimits struct {
	Calls      int64 `json:"calls"`
	Tokens     int64 `json:"tokens"`
	Micros     int64 `json:"micros"`
	Workers    int   `json:"workers"`
	Concurrent int   `json:"concurrent"`
	Minutes    int   `json:"minutes"`
}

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

// ResearchPlanConfig is reused by TriggerConfig to share schedule validation
// and timezone/DST arithmetic without retaining legacy research_plans rows.
type ResearchPlanConfig struct {
	Interval     *ResearchInterval  `json:"interval,omitempty"`
	Template     string             `json:"template"`
	Instructions string             `json:"instructions"`
	Schedule     objective.Schedule `json:"schedule"`
	Baseline     string             `json:"baseline"`
	Version      int64              `json:"version,omitempty"`
	Approval     string             `json:"approval"`
	Limits       ResearchLimits     `json:"limits"`
}

func (c ResearchPlanConfig) Preview(now time.Time) ([]time.Time, error) {
	l := c.Limits
	if len(c.Instructions) > 4000 || !c.validSchedule() ||
		(l.Calls != 0 && (l.Calls < 2 || l.Calls > 10000)) ||
		(l.Tokens != 0 && (l.Tokens < 4096 || l.Tokens > 1000000000)) ||
		l.Micros < 0 || l.Micros > 1000000000000 ||
		l.Workers < 1 || l.Workers > MaxExplorationWorkers ||
		l.Concurrent < 1 || l.Concurrent > 32 ||
		(l.Minutes != 0 && (l.Minutes < 1 || l.Minutes > 10080)) {
		return nil, ErrResearch
	}
	first, err := c.next(now)
	if err != nil {
		return nil, ErrResearch
	}
	return c.previewFrom(first)
}

func (c ResearchPlanConfig) previewFrom(first time.Time) ([]time.Time, error) {
	slots := []time.Time{first.UTC()}
	for len(slots) < 3 {
		next, err := c.next(slots[len(slots)-1])
		if err != nil {
			return nil, ErrResearch
		}
		slots = append(slots, next)
	}
	return slots, nil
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

type ResearchFire struct {
	Replay   bool   `json:"replay,omitempty"`
	ID       int64  `json:"id"`
	Task     int64  `json:"exploration_id,omitempty"`
	Revision int64  `json:"exploration_revision,omitempty"`
	InPlace  bool   `json:"in_place,omitempty"`
	State    string `json:"state"`
	Reason   string `json:"reason"`
}

func addNotice(ctx context.Context, tx *sql.Tx, fire int64, category, key, detail string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO public.research_inbox(project_id,fire_id,category,event_key,detail)
 SELECT project_id,id,$2,$3,$4 FROM public.research_fires WHERE id=$1 ON CONFLICT DO NOTHING`, fire, category, key, detail)
	return err
}

func (s *AegissStore) ReadResearchNotice(ctx context.Context, project, id int64) error {
	var read int64
	return s.pool.QueryRowContext(ctx, `UPDATE public.research_inbox SET read_at=coalesce(read_at,now()) WHERE project_id=$1 AND id=$2 RETURNING id`, project, id).Scan(&read)
}

func researchDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func requestDigest(v any) string {
	raw, _ := json.Marshal(v)
	return researchDigest(raw)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
