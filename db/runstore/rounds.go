package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/wingbywings/Aegiss/internal/evaluation"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

// Mark only the owner messages present in a completed model request. This
// records inclusion in context, not agreement with a suggestion.
func (s *AegissStore) MarkContext(ctx context.Context, claim RunPlanning, session AgentSession, hints []string) error {
	if len(hints) == 0 {
		return nil
	}
	_, err := s.pool.ExecContext(ctx, `UPDATE public.agent_messages m SET context_round=$4
 FROM public.agent_sessions recipient,public.runs r
 WHERE (recipient.project_id,recipient.run_id,recipient.id)=(m.project_id,m.run_id,m.recipient_id)
 AND m.project_id=$1 AND m.run_id=$2 AND m.sender_id IS NULL AND m.context_round IS NULL
 AND (CASE WHEN $7::bigint>0 THEN recipient.id=$7 ELSE recipient.path=$3 OR ($3='planner' AND recipient.path='main') END)
 AND m.body=ANY($5) AND m.expires_at>clock_timestamp()
 AND r.project_id=$1 AND r.id=$2 AND r.revision=$6 AND r.state='planning'`, claim.Run.ProjectID, claim.Run.ID, session.Path, claim.Run.Round+1, hints, claim.Run.Revision, workerRecipient(session))
	return err
}

const MaxRounds = 6

// Caller holds the Run row lock. Never replay an external action, a fixed
// delegation or a signed workflow by silently switching to model planning.
func queueFeedback(ctx context.Context, tx *sql.Tx, run ProjectRun, reason string, rejected bool) (bool, error) {
	if (run.Mode != "auto" && run.Mode != "objective") || run.Round >= MaxRounds {
		return false, nil
	}
	var safe bool
	err := tx.QueryRowContext(ctx, `SELECT
 NOT (definition ?| array['steps','delegations','research','skill'])
 AND NOT EXISTS(SELECT 1 FROM public.run_attempts WHERE project_id=$1 AND run_id=$2 AND effect='external')
 AND NOT EXISTS(SELECT 1 FROM public.device_operations WHERE project_id=$1 AND run_id=$2)
 FROM public.task_revisions WHERE project_id=$1 AND task_id=$3 AND revision=$4`, run.ProjectID, run.ID, run.TaskID, run.TaskRevision).Scan(&safe)
	if err != nil || !safe {
		return false, err
	}
	// Fence concurrent pure file attempts. Committed intermediate files survive
	// a failed batch, and remain addressable by artifact name on the next turn.
	if _, err = tx.ExecContext(ctx, `UPDATE public.run_attempts SET state='interrupted',receipt='{"reason":"superseded"}'
 WHERE project_id=$1 AND run_id=$2 AND state='running'`, run.ProjectID, run.ID); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `WITH retired AS (
 UPDATE public.run_steps SET retired=true,retired_round=$4 WHERE project_id=$1 AND run_id=$2 AND NOT retired
 AND (state<>'succeeded' OR ($3 AND NOT intermediate)) RETURNING step_key)
 DELETE FROM public.run_artifacts a USING public.run_attempts t,retired s
 WHERE (a.project_id,a.run_id,a.attempt_id)=(t.project_id,t.run_id,t.id)
 AND a.project_id=$1 AND a.run_id=$2 AND t.step_key=s.step_key`, run.ProjectID, run.ID, rejected, run.Round); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.runs SET generation=generation+1,feedback=$3,more_work=false,plan_lease_until=NULL WHERE project_id=$1 AND id=$2`, run.ProjectID, run.ID, reason); err != nil {
		return false, err
	}
	_, err = transitionRun(ctx, tx, run, "queued", "run.replanning", map[string]any{"round": run.Round + 1, "reason": reason, "state": "queued"})
	return err == nil, err
}

// Retired files remain available through their evidence package, never as
// live inputs. Only the previous plan is needed to diagnose a repeated action.
func (s *AegissStore) RejectedPlan(ctx context.Context, run ProjectRun) ([]taskplan.Step, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT spec FROM public.run_steps WHERE project_id=$1 AND run_id=$2 AND retired_round=$3 ORDER BY position`, run.ProjectID, run.ID, run.Round)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var plan []taskplan.Step
	for rows.Next() {
		var raw []byte
		var step taskplan.Step
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &step); err != nil {
			return nil, err
		}
		plan = append(plan, step)
	}
	return plan, rows.Err()
}

func reviewGap(e evaluation.Evidence, verdicts []evaluation.Verdict) string {
	var gaps []string
	for _, c := range e.Checks {
		if !c.Passed {
			if strings.HasPrefix(c.Key, "goal:") && strings.HasPrefix(c.Reason, "unmet: ") {
				gaps = append(gaps, c.Key+" "+c.Reason)
				continue
			}
			if c.Reason != "report_missing_coverage" && c.Reason != "report_delivery_mismatch" && c.Reason != "text_target_mismatch" && !strings.HasPrefix(c.Reason, "orders_") {
				return ""
			}
			gaps = append(gaps, c.Reason)
		}
	}
	for _, v := range verdicts {
		if v.Decision != "fail" {
			return ""
		}
		gaps = append(gaps, "judge: "+v.Reason)
	}
	if len(gaps) == 0 {
		return ""
	}
	raw, _ := json.Marshal(gaps)
	return string(raw)
}

// VisitInterruptedPlan provides the last failed root attempts for this round
// only. The caller reduces them to validation codes, never transcript text.
func (s *AegissStore) VisitInterruptedPlan(ctx context.Context, claim RunPlanning, visit func(string)) error {
	rows, err := s.pool.QueryContext(ctx, `SELECT m.response
 FROM public.run_events e
 JOIN public.agent_sessions a ON (a.project_id,a.run_id,a.claim_revision)=(e.project_id,e.run_id,e.revision-1)
 JOIN public.model_calls m ON (m.project_id,m.run_id,m.session_id)=(a.project_id,a.run_id,a.id)
 WHERE e.project_id=$1 AND e.run_id=$2 AND e.seq=$3 AND e.kind='run.waiting' AND e.payload->>'kind'='stalled'
 AND a.path='planner' AND a.state='interrupted' AND m.response IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM public.run_events later WHERE later.project_id=e.project_id AND later.run_id=e.run_id
  AND later.seq>e.seq AND later.kind='run.plan_resolved' AND later.payload->>'state'='running')
 ORDER BY m.id DESC LIMIT 6`, claim.Run.ProjectID, claim.Run.ID, claim.RetrySeq)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var reply string
		if err := rows.Scan(&reply); err != nil {
			return err
		}
		visit(reply)
	}
	return rows.Err()
}

// StartGoalReview wakes the pinned planner only under the evaluator lease.
// A reclaimed evaluation must supersede the previous proof session.
func (s *AegissStore) StartGoalReview(ctx context.Context, run ProjectRun, def taskplan.Definition) (RunPlanning, error) {
	claim := RunPlanning{Run: run, Definition: def}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return claim, err
	}
	defer tx.Rollback()
	if err = lockRunLease(ctx, tx, run, "evaluating"); err != nil {
		return claim, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.agent_sessions SET state='interrupted',ended_at=clock_timestamp()
 WHERE project_id=$1 AND run_id=$2 AND path='planner/proof' AND state='active'`, run.ProjectID, run.ID); err != nil {
		return claim, err
	}
	claim.Profile, err = readRunPlannerProfile(ctx, tx, run.ProjectID, run.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return claim, err
	}
	claim.Session, err = insertAgentSession(ctx, tx, run, 0, 0, def.PlannerRole, "planner", "planner/proof", 0, sessionScope{Outputs: def.Outputs})
	if err != nil {
		return claim, err
	}
	return claim, tx.Commit()
}
