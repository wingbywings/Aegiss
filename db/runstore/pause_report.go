package runstore

import (
	"context"
	"encoding/json"
	"time"
)

// Both consumers use a single MVCC snapshot. There is deliberately no
// fallback to "last notice": it might be from a different pause or revision.
// $1 task, $2 summary sentinel, $3 optional incident, $4 offset, $5 project.
const pauseSnapshot = `
WITH task AS (
 SELECT id,project_id,status,revision,summary FROM public.explorations
 WHERE id=$1 AND ($5::bigint=0 OR project_id=$5)
), incident AS (
 SELECT p.* FROM public.exploration_pauses p JOIN task e ON p.exploration_id=e.id
 WHERE CASE WHEN $3::text<>'' THEN p.id::text=$3 ELSE
 p.revision=e.revision AND p.resumed_at IS NULL AND e.status='paused' AND e.summary=$2 END
), events AS (
 SELECT i.* FROM public.exploration_interrupts i JOIN task e ON e.id=i.exploration_id
 LEFT JOIN incident p ON true
 WHERE i.kind IN ('pause','approval') AND
 ((p.id IS NOT NULL AND i.pause_id=p.id AND i.revision=p.revision) OR
 (p.id IS NULL AND $3='' AND i.pause_id IS NULL AND i.resumed_at IS NULL
 AND e.status='paused' AND e.summary=$2 AND i.revision=e.revision))
), affected AS (
 SELECT a.id,a.intent_id,a.interrupt_cause AS cause,a.started_at,a.finished_at,a.state
 FROM public.exploration_attempts a JOIN task e ON a.exploration_id=e.id
 WHERE a.pause_id=(SELECT id FROM incident) OR a.id IN (SELECT attempt_id FROM events)
), details AS (
 SELECT i.event_id AS id,i.kind,i.attempt_id,i.queued_at,i.resolution,i.resolved_at,
 r.tool,r.state,r.started_at,r.finished_at,r.observation->>'returned_at' AS returned_at,
 coalesce(r.exit_code,(r.observation->>'exit_code')::int) AS exit_code,
 coalesce((r.observation->>'size_bytes')::bigint,r.size_bytes) AS size_bytes,
 r.observation->>'cancellation' AS cancellation,
 CASE WHEN (r.observation->>'returned_at')::timestamptz>=r.finished_at
 THEN round(1000*extract(epoch FROM (r.observation->>'returned_at')::timestamptz-r.finished_at)) END AS late_ms,
 q.status AS approval_status
 FROM events i LEFT JOIN public.execution_receipts r ON i.kind='pause' AND r.id=i.event_id
 AND r.exploration_id=i.exploration_id AND r.revision=i.revision AND r.attempt_id=i.attempt_id
 LEFT JOIN public.approval_requests q ON i.kind='approval' AND q.id=i.event_id AND q.exploration_id=i.exploration_id
), report AS (
 SELECT e.project_id,e.id,e.status,e.summary,
 jsonb_build_object(
 'exploration_id',e.id,'revision',coalesce(p.revision,e.revision),'as_of',statement_timestamp(),
 'state',CASE WHEN $3='' AND (e.status<>'paused' OR e.summary<>$2) THEN 'none'
 WHEN NOT EXISTS(SELECT FROM events WHERE activity_id IS NOT NULL) THEN 'pending' ELSE 'ready' END,
 'incident',p.id,'activity_id',(SELECT min(activity_id) FROM events),
 'started_at',p.started_at,'resumed_at',p.resumed_at,'cause',p.cause,'root_attempt',p.root_attempt,
 'legacy',p.id IS NULL AND EXISTS(SELECT FROM events),
 'resources',coalesce(p.resources,'[]'::jsonb),
 'attempts',coalesce((SELECT jsonb_agg(a ORDER BY a.id) FROM affected a),'[]'),
 'confirmed', (SELECT count(*) FROM public.execution_receipts x WHERE x.exploration_id=e.id
 AND x.attempt_id IN (SELECT id FROM affected) AND x.state='ok'),
 'failed', (SELECT count(*) FROM public.execution_receipts x WHERE x.exploration_id=e.id
 AND x.attempt_id IN (SELECT id FROM affected) AND x.state='failed'),
 'requests',coalesce((SELECT jsonb_agg(req) FROM (SELECT requested_at,actor,attempt_id,reason,accepted
 FROM public.exploration_control_audit WHERE exploration_id=e.id AND attempt_id IN (SELECT id FROM affected)
 ORDER BY requested_at DESC LIMIT 20) req),'[]'),
 'total',(SELECT count(*) FROM events),
 'unreviewed',(SELECT count(*) FROM events WHERE kind='pause' AND resolved_at IS NULL),
 'approvals',(SELECT count(*) FROM events WHERE kind='approval'),
 'notification_count',(SELECT count(DISTINCT activity_id) FROM events),
 'reviewed',(SELECT count(*) FROM events WHERE kind='pause' AND resolved_at IS NOT NULL),
 'offset',$4::int,
 'items',coalesce((SELECT jsonb_agg(d) FROM (SELECT * FROM details
 ORDER BY queued_at NULLS LAST,kind,id LIMIT 20 OFFSET $4::int) d),'[]')
 ) AS body
 FROM task e LEFT JOIN incident p ON true WHERE $3='' OR p.id IS NOT NULL
)
`

func (es *ExplorationStore) PauseReport(ctx context.Context, project int64, incident string, offset int) (json.RawMessage, error) {
	var body []byte
	err := es.store.pool.QueryRowContext(ctx, pauseSnapshot+"SELECT body FROM report", es.expID, UnconfirmedOperationSummary, incident, offset, project).Scan(&body)
	return body, err
}

// A window is [from, until). A request, an interrupted attempt and a pause
// are three different units. No historical classification is inferred.
const pauseMetricsSQL = `
WITH task AS (SELECT id FROM public.explorations WHERE project_id=$1 AND ($2::bigint=0 OR id=$2)),
 a AS (SELECT a.id,a.started_at,a.finished_at,a.interrupt_cause FROM public.exploration_attempts a JOIN task e ON e.id=a.exploration_id
 WHERE (a.started_at>=$3 AND a.started_at<$4) OR (a.finished_at>=$3 AND a.finished_at<$4)),
 p AS (SELECT p.id,p.root_attempt,p.exploration_id,p.revision,p.cause,p.started_at FROM public.exploration_pauses p JOIN task e ON e.id=p.exploration_id
 WHERE p.started_at>=$3 AND p.started_at<$4 AND p.entered_from_open),
 r AS (SELECT x.tool,x.state FROM public.execution_receipts x JOIN task e ON e.id=x.exploration_id
 WHERE (x.finished_at>=$3 AND x.finished_at<$4) OR (x.state='pending' AND x.started_at>=$3 AND x.started_at<$4)),
 k AS (SELECT a.id FROM a WHERE a.interrupt_cause='planner_kill' AND a.finished_at>=$3 AND a.finished_at<$4),
 requests AS (SELECT x.*,row_number() OVER (
 PARTITION BY x.exploration_id,x.attempt_id,x.actor,x.action,x.accepted ORDER BY x.requested_at,x.id
 ) AS ordinal FROM public.exploration_control_audit x JOIN task e ON e.id=x.exploration_id
 WHERE x.requested_at>=$3 AND x.requested_at<$4),
 totals AS (SELECT
 (SELECT count(*) FROM p) AS pauses,
 (SELECT count(*) FROM a WHERE started_at>=$3 AND started_at<$4) AS attempts,
 (SELECT count(*) FROM r WHERE state='unknown') AS unknown,
 (SELECT count(*) FROM r WHERE state IN ('ok','failed','unknown')) AS settled,
 (SELECT count(*) FROM k) AS terminated,
 (SELECT count(*) FROM k WHERE EXISTS(SELECT FROM public.execution_receipts x
 WHERE x.attempt_id=k.id AND x.state='unknown')) AS terminated_unknown)
SELECT to_jsonb(t) || jsonb_build_object(
 'as_of',statement_timestamp(),'from',$3::timestamptz,'until',$4::timestamptz,
 'pauses_per_100',round(100.0*t.pauses/nullif(t.attempts,0),2),
 'unknown_percent',round(100.0*t.unknown/nullif(t.settled,0),2),
 'terminated_unknown_percent',round(100.0*t.terminated_unknown/nullif(t.terminated,0),2),
 'pending',(SELECT count(*) FROM r WHERE state='pending'),
 'affected_attempts',(SELECT count(*) FROM public.exploration_attempts a JOIN p ON a.pause_id=p.id),
 'notifications',(SELECT count(DISTINCT i.activity_id) FROM public.exploration_interrupts i JOIN p ON p.id=i.pause_id),
 'reviewed_receipts',(SELECT count(*) FROM public.exploration_interrupts i JOIN p ON p.id=i.pause_id
 WHERE i.kind='pause' AND i.resolved_at IS NOT NULL),
 'manual_pauses',(SELECT count(*) FROM requests WHERE action='pause' AND actor='operator' AND accepted),
 'unlinked_events',(SELECT count(*) FROM public.exploration_interrupts i JOIN task e ON e.id=i.exploration_id
 WHERE i.kind IN ('pause','approval') AND i.pause_id IS NULL AND i.queued_at>=$3 AND i.queued_at<$4),
 'undated_events',(SELECT count(*) FROM public.exploration_interrupts i JOIN task e ON e.id=i.exploration_id
 WHERE i.kind IN ('pause','approval') AND i.queued_at IS NULL),
 'by_cause',coalesce((SELECT jsonb_object_agg(cause,n) FROM (SELECT cause,count(*) n FROM p GROUP BY cause) c),'{}'),
 'by_tool',coalesce((SELECT jsonb_agg(s) FROM (SELECT tool,count(*) FILTER(WHERE state='unknown') AS unknown,
 count(*) FILTER(WHERE state<>'pending') AS settled FROM r GROUP BY tool ORDER BY tool) s),'[]'),
 'requests',coalesce((SELECT jsonb_agg(s) FROM (SELECT actor,reason,count(*) AS requested,count(*) FILTER(WHERE accepted) AS accepted,
 count(DISTINCT a.id) AS terminated,count(DISTINCT p.id) AS pauses FROM requests q
 LEFT JOIN a ON q.attempt_id=a.id AND q.accepted AND q.ordinal=1 AND a.finished_at>=$3 AND a.finished_at<$4
 AND a.interrupt_cause=CASE q.actor WHEN 'planner' THEN 'planner_kill' WHEN 'operator' THEN 'operator_kill' END
 LEFT JOIN p ON p.root_attempt=a.id WHERE q.action='kill' GROUP BY actor,reason) s),'[]'),
 'recent',coalesce((SELECT jsonb_agg(s) FROM (SELECT id,exploration_id,revision,started_at,cause FROM p ORDER BY started_at DESC LIMIT 20) s),'[]')
) FROM totals t`

func (s *AegissStore) PauseMetrics(ctx context.Context, project, task int64, from, until time.Time) (json.RawMessage, error) {
	var body []byte
	err := s.pool.QueryRowContext(ctx, pauseMetricsSQL, project, task, from, until).Scan(&body)
	return body, err
}
