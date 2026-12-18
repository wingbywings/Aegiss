package runstore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func slotRole(ctx context.Context, tx *sql.Tx, project int64, slot int) (string, error) {
	key := fmt.Sprintf("worker.%d", slot)
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.agent_roles r JOIN public.agent_versions v
 ON (v.project_id,v.role_key,v.version)=(r.project_id,r.role_key,r.current_version)
 WHERE r.project_id=$1 AND r.role_key=$2 AND v.kind='worker')`, project, key).Scan(&exists); err != nil {
		return "", err
	}

	if exists {
		return key, nil
	}
	return "worker", nil
}

// QueueWorker allocates a real inbox and identity before a slot is available.
// A restored draft keeps its original identity across planning claims.
func (s *AegissStore) QueueWorker(ctx context.Context, claim RunPlanning, goal taskplan.Subgoal, summary string, origin int64) (AgentSession, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return AgentSession{}, err
	}
	defer tx.Rollback()
	if err := lockPlanningClaim(ctx, tx, claim); err != nil {
		return AgentSession{}, err
	}
	parent := claim.Session
	child, err := insertAgentSession(ctx, tx, claim.Run, parent.ID, 0, "worker", "worker", parent.Path+"/"+goal.Key, 1,
		sessionScope{Inputs: goal.Inputs, Outputs: goal.Outputs, WorkerID: origin, WorkerState: "open", WorkerGoal: summary})
	if err != nil {
		return AgentSession{}, err
	}
	if err := recordSubgoalAssignment(ctx, tx, claim.Run, child); err != nil {
		return AgentSession{}, err
	}
	return child, tx.Commit()
}

// The first claim binds the slot's tools and model. A correction may run on
// another free slot but never changes this worker's existing permissions.
func (s *AegissStore) ActivateWorker(ctx context.Context, claim RunPlanning, worker AgentSession, slot int, recovered bool) (AgentSession, error) {
	if slot < 1 || slot > claim.Run.Workers {
		return AgentSession{}, ErrAegissConflict
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return AgentSession{}, err
	}
	defer tx.Rollback()
	if err = lockPlanningClaim(ctx, tx, claim); err != nil {
		return AgentSession{}, err
	}
	key, err := slotRole(ctx, tx, claim.Run.ProjectID, slot)
	if err != nil {
		return AgentSession{}, err
	}
	if err = bindRunRole(ctx, tx, claim.Run, key); err != nil {
		return AgentSession{}, err
	}
	state := "running"
	if recovered {
		state = "done"
	}
	res, err := tx.ExecContext(ctx, `UPDATE public.agent_sessions s SET
 role_key=CASE WHEN s.snapshot ? 'worker_slot' THEN s.role_key ELSE b.role_key END,
 role_version=CASE WHEN s.snapshot ? 'worker_slot' THEN s.role_version ELSE b.version END,
 snapshot=s.snapshot||jsonb_build_object('worker_slot',$6::int,'worker_state',$7::text)
 FROM public.run_role_bindings b WHERE b.project_id=s.project_id AND b.run_id=s.run_id AND b.role_key=$5
 AND s.project_id=$1 AND s.run_id=$2 AND s.id=$3 AND s.claim_revision=$4 AND s.state='active'
 AND s.snapshot->>'worker_state'='open' AND s.parent_id=$8`, claim.Run.ProjectID, claim.Run.ID, worker.ID, claim.Run.Revision, key, slot, state, claim.Session.ID)
	if err != nil {
		return AgentSession{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return AgentSession{}, ErrAegissStale
	}
	item, err := scanAgentSession(tx.QueryRowContext(ctx, `SELECT `+sessionFields+sessionJoin+`WHERE s.project_id=$1 AND s.run_id=$2 AND s.id=$3 AND v.kind='worker'`, claim.Run.ProjectID, claim.Run.ID, worker.ID))
	if err != nil {
		return AgentSession{}, err
	}
	return item, tx.Commit()
}

func (s *AegissStore) SetWorkerState(ctx context.Context, claim RunPlanning, worker AgentSession, state, correction string) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockPlanningClaim(ctx, tx, claim); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE public.agent_sessions SET snapshot=snapshot||jsonb_build_object('worker_state',$5::text)
 || CASE WHEN $6::text<>'' THEN jsonb_build_object('worker_goal',$6::text) ELSE '{}'::jsonb END
 WHERE project_id=$1 AND run_id=$2 AND id=$3 AND claim_revision=$4 AND state='active' AND parent_id=$7 AND snapshot ? 'worker_state'`,
		claim.Run.ProjectID, claim.Run.ID, worker.ID, claim.Run.Revision, state, correction, claim.Session.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrAegissStale
	}
	if state == "open" {
		if err = insertAgentTrace(ctx, tx, claim.Run, worker.ID, "intent.steered", worker.Path); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Source collection is synchronous. Its inbox must close before the slot
// is used for a delegated intent, even if the current round later stalls.
func (s *AegissStore) FinishSourceCollection(ctx context.Context, claim RunPlanning, worker AgentSession) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockPlanningClaim(ctx, tx, claim); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE public.agent_sessions SET state='completed',ended_at=clock_timestamp()
 WHERE project_id=$1 AND run_id=$2 AND id=$3 AND claim_revision=$4 AND parent_id=$5
 AND path IN ('planner/@sources-false','planner/@sources-true') AND state='active' AND attempt_id IS NULL`,
		claim.Run.ProjectID, claim.Run.ID, worker.ID, claim.Run.Revision, claim.Session.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrAegissStale
	}
	return tx.Commit()
}
