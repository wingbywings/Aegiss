package runstore

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

// ProofGap is a deterministic evidence rejection, never an infrastructure failure.
type ProofGap struct {
	Code       string   `json:"code"`
	Goal       int64    `json:"goal_id,omitempty"`
	Source     int64    `json:"source_task,omitempty"`
	Message    string   `json:"message"`
	Action     string   `json:"action"`
	Candidates []string `json:"candidates,omitempty"`
	Failures   int      `json:"failures,omitempty"`
	Stalled    bool     `json:"stalled,omitempty"`
}

func (p *ProofGap) Error() string { return p.Message + "; " + p.Action }
func (p *ProofGap) JSON() string  { raw, _ := json.Marshal(p); return string(raw) }

func proofError(code, message string) *ProofGap {
	return &ProofGap{Code: code, Message: message, Action: "check the goal requirements and correct the cited evidence before retrying"}
}

func stallLimit() int {
	if n, err := strconv.Atoi(os.Getenv("AEGISS_PROOF_STALL_LIMIT")); err == nil && (n == 0 || n >= 2) {
		return n
	}
	return 3
}

// Only the unmet requirement identifies a gap. New fact IDs and permutations
// of the same candidates do not constitute progress.
func (es *ExplorationStore) RecordProofGap(ctx context.Context, goal int64, call string, p ProofGap) (ProofGap, error) {
	if p.Goal == 0 {
		p.Goal = goal
	}
	limit := stallLimit()
	if limit == 0 {
		return p, nil
	}
	if call == "" {
		call = rand.Text()
	}
	key := toolreceipt.Hash([]byte(fmt.Sprintf("%s/%d/%s", p.Code, p.Source, p.Message)))
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	var rev int64
	if err = tx.QueryRowContext(ctx, `SELECT e.revision FROM public.explorations e JOIN public.exploration_nodes n ON n.exploration_id=e.id AND n.revision=e.revision
 WHERE e.id=$1 AND n.id=$2 AND n.kind='goal' AND e.status='open' AND ($3::bigint=0 OR e.revision=$3) FOR UPDATE OF e`, es.expID, p.Goal, ExecutionRevision(ctx)).Scan(&rev); err != nil {
		return p, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO public.exploration_proof_gaps(exploration_id,revision,goal_id,call_id,gap_key,detail)
 VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, es.expID, rev, p.Goal, call, key, p.JSON())
	if err != nil {
		return p, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if _, err = tx.ExecContext(ctx, `UPDATE public.exploration_proof_gaps SET resolved_at=now() WHERE exploration_id=$1 AND revision=$2 AND goal_id=$3 AND resolved_at IS NULL AND gap_key<>$4`, es.expID, rev, p.Goal, key); err != nil {
			return p, err
		}
	}
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM public.exploration_proof_gaps WHERE exploration_id=$1 AND revision=$2 AND goal_id=$3 AND gap_key=$4 AND resolved_at IS NULL`, es.expID, rev, p.Goal, key).Scan(&p.Failures)
	if err != nil {
		return p, err
	}
	p.Stalled = p.Failures >= limit
	if p.Stalled {
		p.Action += ". Stop duplicate dispatch. Use new evidence or ask the operator for a correction"
		if n > 0 && p.Failures == limit {
			_, err = tx.ExecContext(ctx, `INSERT INTO public.task_activities(exploration_id,worker,kind,tool,is_error,summary,detail) VALUES($1,'planner','result','proof-stalled',true,$2,$3)`, es.expID, fmt.Sprintf("Goal #%d · %s · %s", p.Goal, p.Code, p.Message), p.JSON())
			if err != nil {
				return p, err
			}
		}
	} else if p.Failures >= 2 {
		p.Action += ". Do not repeat identical evidence"
	}
	return p, tx.Commit()
}

func (es *ExplorationStore) ClearProofGaps(ctx context.Context, goal int64) error {
	_, err := es.store.pool.ExecContext(ctx, `UPDATE public.exploration_proof_gaps g SET resolved_at=now() FROM public.explorations e
 WHERE e.id=$1 AND e.id=g.exploration_id AND e.revision=g.revision AND ($2::bigint=0 OR e.revision=$2) AND ($3::bigint=0 OR goal_id=$3) AND resolved_at IS NULL`, es.expID, ExecutionRevision(ctx), goal)
	return err
}

// A stalled goal cannot consume more dispatches. Other open goals continue.
func (es *ExplorationStore) ProofWait(ctx context.Context, parent int64) (blocked, all bool, err error) {
	limit := stallLimit()
	if limit == 0 {
		return false, false, nil
	}
	err = es.store.pool.QueryRowContext(ctx, `WITH stalled AS (
 SELECT goal_id FROM public.exploration_proof_gaps g JOIN public.explorations e ON e.id=g.exploration_id AND e.revision=g.revision
 WHERE e.id=$1 AND ($2::bigint=0 OR e.revision=$2) AND resolved_at IS NULL GROUP BY goal_id,gap_key HAVING count(*)>=$3
 ), available AS (
 SELECT n.id FROM public.exploration_nodes n JOIN public.explorations e ON n.exploration_id=e.id AND e.revision=n.revision
 WHERE e.id=$1 AND n.kind='goal' AND n.state='open' AND NOT n.payload @> '{"pending_confirmation":true}' AND n.id NOT IN (SELECT goal_id FROM stalled)
 ) SELECT EXISTS(SELECT FROM stalled) AND NOT EXISTS(SELECT FROM available WHERE id=$4),
 EXISTS(SELECT FROM stalled) AND NOT EXISTS(SELECT FROM available)`, es.expID, ExecutionRevision(ctx), limit, parent).Scan(&blocked, &all)
	return
}

func AsProofGap(err error) *ProofGap {
	var gap *ProofGap
	if errors.As(err, &gap) {
		return gap
	}
	if errors.Is(err, ErrResearch) {
		return proofError("research_invalid", err.Error())
	}
	if errors.Is(err, ErrResearchWithdrawn) {
		return proofError("research_withdrawn", err.Error())
	}
	return nil
}
