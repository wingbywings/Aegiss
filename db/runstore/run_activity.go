package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
)

// RunActivity reads the ledger and the dispatch records in the same statement.
// Use explicit fields even for JSON columns. Model replies, task text, message
// bodies, credentials and raw receipts must never be included in the feed.
func (s *AegissStore) RunActivity(ctx context.Context, project, run int64) (json.RawMessage, error) {
	var raw json.RawMessage
	err := s.pool.QueryRowContext(ctx, runActivitySQL, project, run, false).Scan(&raw)
	return raw, err
}

const runActivitySQL = `
 SELECT jsonb_build_object('revision',r.revision,
 'worker_limit',CASE WHEN EXISTS (SELECT 1 FROM public.run_planner_profiles rp JOIN public.planner_profiles p
 ON (p.project_id,p.id)=(rp.project_id,rp.profile_id)
 WHERE rp.run_id=r.id AND rp.project_id=r.project_id AND p.definition->>'workflow'='serial') THEN 1 ELSE r.worker_limit END,
 'inputs',coalesce((
 SELECT jsonb_agg(jsonb_build_object('id',i.upload_id::text,'name',u.display_name,
 'sha256',i.snapshot->>'sha256','size_bytes',(i.snapshot->>'size_bytes')::bigint) ORDER BY i.upload_id)
 FROM public.run_inputs i JOIN public.uploads u ON (u.project_id,u.id)=(i.project_id,i.upload_id)
 WHERE i.project_id=$1 AND i.run_id=$2),'[]'),
 'sessions', coalesce((
 SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
  'id',s.id::text,'parent',s.parent_id::text,'role',v.kind,'role_key',s.role_key,'label',v.label,
  'path',s.path,'claim',s.claim_revision,'state',s.state,'at',s.created_at,'end',s.ended_at,
  'inputs',s.snapshot->'inputs','outputs',s.snapshot->'outputs','worker_slot',s.snapshot->'worker_slot',
  'worker_id',CASE WHEN v.kind='worker' AND (s.attempt_id IS NULL OR s.snapshot ? 'worker_slot' OR owner.snapshot ? 'worker_slot')
    THEN coalesce(s.snapshot->>'worker_id',owner.snapshot->>'worker_id',owner.id::text,s.id::text) END,
  'worker_state',CASE WHEN s.state='active' THEN s.snapshot->>'worker_state' END,
  'worker_goal',CASE WHEN $3 THEN s.snapshot->>'worker_goal' END,
  'step',a.step_key,'attempt',a.number,'operation',t.spec->>'operation',
  'after',t.spec->'after','result',a.state,'reason',left(a.receipt->>'reason',200),'retired',t.retired
 )) ORDER BY s.id)
 FROM public.agent_sessions s
 JOIN public.agent_versions v ON (s.project_id,s.role_key,s.role_version)=(v.project_id,v.role_key,v.version)
 LEFT JOIN public.agent_sessions owner ON s.attempt_id IS NOT NULL AND (owner.project_id,owner.run_id,owner.id)=(s.project_id,s.run_id,s.parent_id)
 LEFT JOIN public.run_attempts a ON (a.project_id,a.run_id,a.id)=(s.project_id,s.run_id,s.attempt_id)
 LEFT JOIN public.run_steps t ON (t.project_id,t.run_id,t.step_key)=(a.project_id,a.run_id,a.step_key)
 WHERE s.project_id=$1 AND s.run_id=$2),'[]'),
 'calls', coalesce((
 SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
  'id',id::text,'session',session_id::text,'model',model,'state',state,'at',created_at,
  'input',usage->'input_tokens','output',usage->'output_tokens','used',used_micros,'priced',pricing->'priced'
 )) ORDER BY id) FROM public.model_calls WHERE project_id=$1 AND run_id=$2),'[]'),
 'events',coalesce((
 SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
  'seq',seq,'revision',revision,'at',created_at,'kind',kind,'state',payload->>'state',
  'round',payload->'round','steps',payload->'steps','reason',left(payload->>'reason',200)
 )) ORDER BY seq) FROM public.run_events WHERE project_id=$1 AND run_id=$2 AND kind LIKE 'run.%'),'[]'),
 'trace',coalesce((
 SELECT jsonb_agg(jsonb_build_object('id',id::text,'session',session_id::text,'at',created_at,
 'kind',kind,'ref',CASE WHEN kind LIKE 'browser.%' THEN split_part(reference,' ',1) ELSE left(reference,200) END,
 'metrics',CASE WHEN kind IN ('browser.completed','browser.failed') AND position(' {' in reference)>0
 THEN substring(reference from position(' {' in reference)+1)::jsonb END) ORDER BY id)
 FROM public.agent_trace WHERE project_id=$1 AND run_id=$2 AND kind IN
 ('subgoal.assigned','proposal.submitted','proposal.recovered','intent.stopped','intent.steered','model.settled','model.unknown','model.reconciled','source.reading','source.extracted','source.unavailable','project.recalled','project.provisional','report.retry','skill.pinned','skill.guidance','browser.started','browser.completed','browser.failed','browser.reused')),'[]')
 ) FROM public.runs r WHERE r.project_id=$1 AND r.id=$2`

// RunConversations reads replies one at a time from the same snapshot as the
// session list. The callback projects only display fields, never raw replies.
func (s *AegissStore) RunConversations(ctx context.Context, project, run int64,
	visit func(id, reply, reason string),
) (json.RawMessage, error) {
	tx, err := s.pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var raw json.RawMessage
	if err := tx.QueryRowContext(ctx, runActivitySQL, project, run, true).Scan(&raw); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id::text,coalesce(response,''),coalesce(reason,'')
 FROM public.model_calls WHERE project_id=$1 AND run_id=$2 AND state <> 'reserved'`, project, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, reply, reason string
		if err := rows.Scan(&id, &reply, &reason); err != nil {
			return nil, err
		}
		visit(id, reply, reason)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return raw, tx.Commit()
}

// RecordReportProgress accepts only stage identifiers or an owner-selected
// source label. Fence the write against a paused or superseded planner.
func (s *AegissStore) RecordReportProgress(ctx context.Context, claim RunPlanning, session AgentSession, kind, ref string) error {
	switch kind {
	case "proposal.recovered", "source.reading", "source.extracted", "source.unavailable", "project.recalled", "project.provisional", "report.retry", "browser.started", "browser.completed", "browser.failed", "browser.reused":
	default:
		return ErrAegissConflict
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockPlanningClaim(ctx, tx, claim); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO public.agent_trace(project_id,run_id,session_id,kind,reference)
 SELECT project_id,run_id,id,$5,$6 FROM public.agent_sessions WHERE project_id=$1 AND run_id=$2
 AND id=$3 AND claim_revision=$4 AND state='active'`, claim.Run.ProjectID, claim.Run.ID, session.ID, claim.Run.Revision, kind, ref)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrAegissStale
	}
	return tx.Commit()
}
