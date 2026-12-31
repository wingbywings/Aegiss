package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"time"
)

var ErrPeriodLimit = errors.New("research period budget reached")
var ErrMissingPrice = errors.New("research period waiting for model pricing")

type periodEditError struct {
	msg string
}

func (e *periodEditError) Error() string { return e.msg }
func (e *periodEditError) Unwrap() error { return ErrAegissStale }

var (
	ErrPeriodTerminal          error = &periodEditError{"research period already ended and cannot be restarted in place"}
	ErrPeriodExpired           error = &periodEditError{"research period deadline expired"}
	ErrPeriodSourceUnavailable error = &periodEditError{"research period source version unavailable"}
	ErrPeriodWorkerLimit       error = &periodEditError{"worker count exceeds research period limit"}
)

// PrepareResearchRun is called once the engine owns this runtime and before
// starting any goroutine. A reservation left by a crash remains fully charged.
func (s *AegissStore) PrepareResearchRun(ctx context.Context, task int64) (int64, bool, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	var fire, deadline int64
	err = tx.QueryRowContext(ctx, `SELECT f.id,coalesce(f.deadline_unix,0)
 FROM public.research_fires f
 JOIN public.explorations e ON e.id=f.exploration_id
 WHERE f.exploration_id=$1
   AND (NOT f.in_place OR f.exploration_revision=e.revision)
 ORDER BY f.id DESC LIMIT 1
 FOR UPDATE OF f`, task).Scan(&fire, &deadline)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.research_call_charges SET state='unknown',finished_at=clock_timestamp() WHERE fire_id=$1 AND state='reserved'`, fire); err != nil {
		return 0, true, err
	}
	if deadline > 0 && deadline <= time.Now().Unix() {
		if err = addNotice(ctx, tx, fire, "budget", "deadline", "deadline"); err != nil {
			return 0, true, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE public.explorations SET status='paused',summary=$2 WHERE id=$1 AND status='open'`, task, "deadline"); err != nil {
			return 0, true, err
		}
	}
	return deadline, true, tx.Commit()
}

// scheduledOutcome checks that no approval requests remain pending before a
// triggered run settles as achieved.
func scheduledOutcome(ctx context.Context, tx *sql.Tx, task int64, _ bool) error {
	var pending bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM public.approval_requests a WHERE a.exploration_id=e.id AND a.status='pending')
 FROM public.research_fires f
 JOIN public.explorations e ON e.id=f.exploration_id
 WHERE e.id=$1
   AND (NOT f.in_place OR f.exploration_revision=e.revision)
 ORDER BY f.id DESC LIMIT 1`, task).Scan(&pending)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if pending {
		return proofError("approval_pending", "resolve pending approval requests before completing this run")
	}
	return nil
}

// UsageCost returns nil for incomplete usage or unknown pricing.
func (price ModelPricing) UsageCost(input, output int64) *int64 {
	if input <= 0 || output <= 0 {
		return nil
	}
	cost, _ := researchCost(price, input, output)
	return cost
}

func researchCost(price ModelPricing, input, output int64) (*int64, error) {
	if !price.Priced {
		return nil, nil
	}
	if price.Input < 0 || price.Output < 0 || input < 0 || output < 0 || input > math.MaxInt64/max(price.Input, 1) || output > (math.MaxInt64-input*price.Input)/max(price.Output, 1) {
		return nil, ErrPeriodLimit
	}
	cost := input*price.Input + output*price.Output
	return &cost, nil
}

// Every worker, fallback and transport retry must take this same row lock.
// The ledger counts in-flight and unknown attempts as well as settled usage.
func (s *AegissStore) ReserveResearchCall(ctx context.Context, task int64, model string, price ModelPricing, input, output int64, final bool) (int64, error) {
	if input < 1 || output < 1 || input > 1e9 || output > 1e9 {
		return 0, ErrPeriodLimit
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// Use the same lock order as settlement. An in-flight pause must win
	// before a worker can reserve the next request.
	var active int64
	if err = tx.QueryRowContext(ctx, `SELECT id FROM public.explorations WHERE id=$1 AND status='open' FOR UPDATE`, task).Scan(&active); err != nil {
		return 0, err
	}
	var fire, project, deadline int64
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT f.id,f.project_id,f.config->'limits',coalesce(f.deadline_unix,0)
 FROM public.research_fires f
 JOIN public.explorations e ON e.id=f.exploration_id
 WHERE f.exploration_id=$1
   AND (NOT f.in_place OR f.exploration_revision=e.revision)
 ORDER BY f.id DESC LIMIT 1
 FOR UPDATE OF f`, task).Scan(&fire, &project, &raw, &deadline)
	if err != nil {
		return 0, err
	}
	var l ResearchLimits
	if err = json.Unmarshal(raw, &l); err != nil {
		return 0, err
	}
	var calls, tokens, spent int64
	err = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(input_tokens+output_tokens),0),coalesce(sum(cost_micros),0) FROM public.research_call_charges WHERE fire_id=$1`, fire).Scan(&calls, &tokens, &spent)
	if err != nil {
		return 0, err
	}
	// Keep one call and 10% of the token/cost envelope for the final planner.
	if !final {
		if l.Calls > 0 {
			l.Calls--
		}
		if l.Tokens > 0 {
			l.Tokens -= l.Tokens / 10
		}
		if l.Micros > 0 {
			l.Micros -= l.Micros / 10
		}
	}
	cost, err := researchCost(price, input, output)
	if err != nil {
		return 0, err
	}
	reason, category, deny := "", "budget", ErrPeriodLimit
	switch {
	case deadline > 0 && deadline <= time.Now().Unix():
		reason = "deadline"
	case l.Micros > 0 && cost == nil:
		reason, deny = "price_unknown", ErrMissingPrice
	case l.Calls > 0 && calls >= l.Calls:
		reason = "calls"
	case l.Tokens > 0 && input+output > l.Tokens-tokens:
		reason = "tokens"
	case l.Micros > 0 && *cost > l.Micros-spent:
		reason = "cost"
	}
	if reason != "" {
		if err = addNotice(ctx, tx, fire, category, reason, reason); err != nil {
			return 0, err
		}
		if deny != ErrPeriodLimit || reason == "deadline" {
			if _, err = tx.ExecContext(ctx, `UPDATE public.explorations SET status='paused',summary=$2 WHERE id=$1 AND status='open'`, task, reason); err != nil {
				return 0, err
			}
		}
		if err = tx.Commit(); err != nil {
			return 0, err
		}
		return 0, deny
	}
	pricing, _ := json.Marshal(price)
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO public.research_call_charges(project_id,fire_id,model,final_round,state,input_tokens,output_tokens,cost_micros,pricing)
 VALUES($1,$2,$3,$4,'reserved',$5,$6,$7,$8) RETURNING id`, project, fire, model, final, input, output, cost, pricing).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (s *AegissStore) SettleResearchCall(ctx context.Context, id, input, output int64) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw []byte
	var fire int64
	err = tx.QueryRowContext(ctx, `SELECT c.pricing,f.id FROM public.research_call_charges c JOIN public.research_fires f ON f.id=c.fire_id WHERE c.id=$1 AND c.state='reserved' FOR UPDATE OF f,c`, id).Scan(&raw, &fire)
	if err != nil {
		return err
	}
	if input <= 0 || output < 0 {
		// Unreported usage cannot safely free tokens or money for other workers.
		_, err = tx.ExecContext(ctx, `UPDATE public.research_call_charges SET state='unknown',finished_at=clock_timestamp() WHERE id=$1`, id)
	} else {
		var price ModelPricing
		if err = json.Unmarshal(raw, &price); err != nil {
			return err
		}
		cost, e := researchCost(price, input, output)
		if e != nil {
			return e
		}
		_, err = tx.ExecContext(ctx, `UPDATE public.research_call_charges SET state='settled',input_tokens=$2,output_tokens=$3,cost_micros=$4,finished_at=clock_timestamp() WHERE id=$1`, id, input, output, cost)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Paused tasks retain their slot. Terminal scheduled periods are immutable:
// a new trial must pass admission and get its own budget and evidence.
func checkPeriodEdit(ctx context.Context, tx *sql.Tx, task int64, workers int, reopen bool) error {
	var workerCap int
	var status string
	var expired bool
	err := tx.QueryRowContext(ctx, `SELECT (f.config->'limits'->>'workers')::int, e.status,
 (coalesce(f.deadline_unix,0)>0 AND f.deadline_unix<=extract(epoch FROM clock_timestamp()))
 FROM public.research_fires f
 JOIN public.explorations e ON e.id=f.exploration_id
 WHERE f.exploration_id=$1
   AND (NOT f.in_place OR f.exploration_revision=e.revision)
 ORDER BY f.id DESC LIMIT 1`, task).Scan(&workerCap, &status, &expired)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if workers > workerCap {
		return ErrPeriodWorkerLimit
	}
	if reopen {
		if status != "open" && status != "paused" {
			return ErrPeriodTerminal
		}
		if expired {
			return ErrPeriodExpired
		}
	}
	return nil
}
