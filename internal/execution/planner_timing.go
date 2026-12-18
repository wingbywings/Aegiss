package execution

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"
)

const PlannerHeartbeat = 10 * time.Minute
const plannerDebounce = 800 * time.Millisecond

// Keep the window fixed even when new events arrive. A stopped worker
// cannot wake the planner, nor postpone the heartbeat for active siblings.
func waitForWorkers(ctx context.Context, events <-chan workerDone, heartbeat time.Duration, finish func(workerDone) error) (string, error) {
	timer := time.NewTimer(heartbeat)
	defer timer.Stop()
	trigger := "heartbeat"
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
			return trigger, nil
		case ev := <-events:
			if err := finish(ev); err != nil {
				return "", err
			}
			if ev.item.status != "stopped" && trigger == "heartbeat" {
				trigger = "worker_done"
				timer.Reset(plannerDebounce)
			}
		}
	}
}

// A retry belongs to one decision only. Reads, inspecting results, asking
// for input and changing the active batch are new decisions.
type decisionRetry struct {
	last, current [32]byte
	count         int
	pending       bool
}

func (r *decisionRetry) observe(raw string, d decision, err error) {
	if err == nil {
		d.Summary = "" // A reworded status does not change the operation.
		body, _ := json.Marshal(d)
		r.current = sha256.Sum256(body)
	} else {
		r.current = sha256.Sum256([]byte(raw))
	}
}

func (s *planningState) beginAttempt(ctx context.Context, attempt int) (bool, error) {
	s.Attempt = attempt
	if !s.retry.pending {
		return true, nil
	}
	s.retry.pending = false
	return s.retry.beforeCorrection(ctx)
}

func (r *decisionRetry) beforeCorrection(ctx context.Context) (bool, error) {
	if r.count > 0 && r.current == r.last {
		return false, nil
	}
	r.last = r.current
	r.count++
	timer := time.NewTimer(time.Duration(r.count) * 3 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-timer.C:
		return true, nil
	}
}
