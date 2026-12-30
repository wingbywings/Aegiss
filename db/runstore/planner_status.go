package runstore

import "context"

// Use the same event-scoped snapshot as the UI. No raw commands, approval
// payloads, container metadata or rendered activity text enter this context.
const plannerStatusSQL = pauseSnapshot + `
 , nodes AS (
 SELECT n.* FROM public.exploration_nodes n JOIN task t ON t.id=n.exploration_id AND n.revision=t.revision WHERE n.state<>'deleted'
)
SELECT e.project_id, jsonb_build_object(
 'exploration_id',e.id,'status',e.status,'as_of',e.body->'as_of',
 'revision',t.revision,'goal',left(x.goal,500),
 'counts',(SELECT jsonb_agg(c) FROM (SELECT kind,state,count(*) AS total FROM nodes GROUP BY kind,state)c),
 'goals',(SELECT jsonb_agg(g) FROM (SELECT id,state,left(payload->>'summary',160) AS summary,origin,
 payload->'pending_confirmation' AS pending_confirmation,payload->'rework_requested' AS rework_requested,
 payload->'acceptance'->'review' AS needs_review FROM nodes WHERE kind='goal' ORDER BY (state='open') DESC,id LIMIT 12)g),
 'workers',(SELECT jsonb_agg(w) FROM (SELECT id,state,attempt_id,left(payload->>'summary',140) AS summary,
 left(blocked_reason,180) AS blocked_reason,payload->'review_of' AS review_of FROM nodes WHERE kind='intent'
 ORDER BY (state IN ('running','paused','blocked','exhausted')) DESC,id DESC LIMIT 16)w),
 'facts',(SELECT jsonb_agg(f) FROM (SELECT id,state,attempt_id,left(payload->>'summary',120) AS summary,
 payload->>'confidence' AS confidence,payload->>'review_result' AS review_result FROM nodes WHERE kind='fact' ORDER BY id DESC LIMIT 8)f),
 'links',(SELECT jsonb_agg(l) FROM (SELECT src_id,rel,dst_id FROM public.exploration_edges l
 JOIN nodes a ON a.id=l.src_id JOIN nodes b ON b.id=l.dst_id WHERE l.exploration_id=e.id ORDER BY l.created_at DESC LIMIT 30)l),
 'proof_gaps',(SELECT jsonb_agg(g) FROM (SELECT goal_id,detail->>'code' AS code,left(detail->>'message',200) AS message,
 left(detail->>'action',160) AS action,created_at FROM public.exploration_proof_gaps WHERE exploration_id=e.id AND revision=t.revision AND resolved_at IS NULL ORDER BY created_at DESC LIMIT 8)g),
 'pause_report',e.body-'resources',
 'pending_approvals',coalesce((SELECT jsonb_agg(p) FROM (
 SELECT id,intent_id,worker,tool,left(reason,300) AS reason,created_at,count(*) OVER() AS total
 FROM public.approval_requests WHERE exploration_id=e.id AND project_id=e.project_id AND status='pending'
 ORDER BY id DESC LIMIT 10) p),'[]')
)::text FROM report e JOIN task t ON e.id=t.id JOIN public.explorations x ON x.id=e.id`

func (s *AegissStore) PlannerSideStatus(ctx context.Context, id int64) (string, error) {
	var project int64
	var data string
	err := s.pool.QueryRowContext(ctx, plannerStatusSQL, id, UnconfirmedOperationSummary, "", 0, 0).Scan(&project, &data)
	if err != nil {
		return "", err
	}
	return s.RedactProjectText(ctx, s.Vault(), project, data)
}
