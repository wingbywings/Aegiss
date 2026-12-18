package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Only a manual resume of this interrupted planning attempt may recover
// proposals. A new instruction, a new round or an intervening control
// invalidates the snapshot. Never restore a cancelled worker from the ledger.
func (s *AegissStore) InterruptedWorkers(ctx context.Context, c RunPlanning) (json.RawMessage, error) {
	var raw []byte
	err := s.pool.QueryRowContext(ctx, `
 SELECT coalesce(a.snapshot->'worker_drafts',
 CASE WHEN e.payload->>'reason'='invalid_intent_decision' AND
     (SELECT count(*) FROM public.agent_sessions w WHERE w.project_id=a.project_id AND w.run_id=a.run_id AND w.parent_id=a.id)=1
 THEN (
   SELECT jsonb_build_object('legacy',jsonb_build_object(
    'worker', (SELECT response FROM public.model_calls m WHERE m.project_id=w.project_id AND m.run_id=w.run_id AND m.session_id=w.id ORDER BY m.id DESC LIMIT 1),
    'assignment',(SELECT response FROM public.model_calls m WHERE m.project_id=a.project_id AND m.run_id=a.run_id AND m.session_id=a.id AND m.created_at<=w.created_at ORDER BY m.id DESC LIMIT 1),
    'approval',(SELECT response FROM public.model_calls m WHERE m.project_id=a.project_id AND m.run_id=a.run_id AND m.session_id=a.id ORDER BY m.id DESC LIMIT 1),
    'sources',(SELECT jsonb_agg(reference) FROM public.agent_trace t WHERE t.project_id=a.project_id AND t.run_id=a.run_id AND t.session_id=a.id AND kind IN ('source.extracted','project.recalled','project.provisional')),
    'slot',w.snapshot->'worker_slot','path',w.path,'role',w.role_key))
   FROM public.agent_sessions w
   WHERE w.project_id=a.project_id AND w.run_id=a.run_id AND w.parent_id=a.id AND w.state='interrupted' AND w.snapshot ? 'worker_slot'
   AND NOT EXISTS(SELECT FROM public.agent_trace t WHERE t.project_id=w.project_id AND t.run_id=w.run_id AND t.session_id=w.id AND t.kind='intent.stopped')
 ) END)
 FROM public.run_events e
 JOIN public.agent_sessions a ON (a.project_id,a.run_id,a.claim_revision)=(e.project_id,e.run_id,e.revision-1)
 WHERE e.project_id=$1 AND e.run_id=$2 AND e.seq=$3 AND e.kind='run.waiting' AND e.payload->>'kind'='stalled'
 AND a.path='planner' AND a.state='interrupted' AND e.revision=$4-2
 AND coalesce(e.payload->>'needs_input','false')='false'
 AND NOT EXISTS (SELECT FROM public.agent_messages m WHERE m.project_id=a.project_id AND m.run_id=a.run_id AND m.sender_id IS NULL
 AND (m.created_at>=a.created_at OR m.expires_at BETWEEN a.created_at AND clock_timestamp()))`, c.Run.ProjectID, c.Run.ID, c.RetrySeq, c.Run.Revision).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return raw, err
}
