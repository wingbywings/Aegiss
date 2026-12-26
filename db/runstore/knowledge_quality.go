package runstore

import (
	"context"
	"encoding/json"
)

// KnowledgeQuality measures attribution within the current task revision.
// Only a cited fact from a finished attempt counts as an evidenced citation.
// A separate count requires that fact to be included in a validated result.
func (s *AegissStore) KnowledgeQuality(ctx context.Context, project, task int64) (json.RawMessage, error) {
	return s.KnowledgeQualityAtRevision(ctx, project, task, 0)
}

// KnowledgeQualityAtRevision also permits reviewing an archived revision of the
// same task, without mixing its evidence with the current revision.
func (s *AegissStore) KnowledgeQualityAtRevision(ctx context.Context, project, task, revision int64) (json.RawMessage, error) {
	var out json.RawMessage
	err := s.pool.QueryRowContext(ctx, `WITH task AS (
 SELECT id,project_id,revision,status FROM public.explorations WHERE project_id=$1 AND id=$2
 ), revisions AS (
 SELECT revision FROM task UNION SELECT r.revision FROM public.exploration_revisions r JOIN task t ON t.id=r.exploration_id
 ), current_task AS (
 SELECT id,project_id,coalesce(nullif($3::bigint,0),revision) AS revision,revision AS current_revision,status FROM task
 WHERE $3=0 OR EXISTS(SELECT FROM revisions WHERE revision=$3)
 ), latest AS (
 SELECT v.id,v.data FROM public.research_versions v JOIN current_task t ON t.id=v.exploration_id AND t.project_id=v.project_id AND t.revision=v.revision
 WHERE v.status IN ('validated','accepted','confirmed') AND v.withdrawn_at IS NULL ORDER BY v.id DESC LIMIT 1
 ), metric_facts AS (
 SELECT DISTINCT n.id AS fact_id FROM latest l CROSS JOIN current_task t
 CROSS JOIN LATERAL jsonb_array_elements_text(coalesce(l.data->'evidence'->'fact_ids','[]'::jsonb)) f
 JOIN public.exploration_nodes n ON n.id=f.value::bigint AND n.exploration_id=t.id AND n.revision=t.revision AND n.kind='fact' AND n.state='confirmed'
 WHERE EXISTS(SELECT FROM jsonb_array_elements(coalesce(l.data->'evidence'->'receipt_ids','[]'::jsonb)) r
 WHERE coalesce(n.payload->'receipt_ids','[]'::jsonb) @> jsonb_build_array(r))
 UNION
 SELECT DISTINCT n.id AS fact_id FROM latest l CROSS JOIN current_task t
 CROSS JOIN LATERAL jsonb_array_elements(coalesce(l.data->'records','[]'::jsonb)) rec
 CROSS JOIN LATERAL jsonb_array_elements_text(coalesce(rec->'evidence'->'fact_ids','[]'::jsonb)) f
 JOIN public.exploration_nodes n ON n.id=f.value::bigint AND n.exploration_id=t.id AND n.revision=t.revision AND n.kind='fact' AND n.state='confirmed'
 WHERE EXISTS(SELECT FROM jsonb_array_elements(coalesce(rec->'evidence'->'receipt_ids','[]'::jsonb)) r
 WHERE coalesce(n.payload->'receipt_ids','[]'::jsonb) @> jsonb_build_array(r))
 UNION
 SELECT DISTINCT n.id FROM latest l CROSS JOIN current_task t
 CROSS JOIN LATERAL jsonb_array_elements(coalesce(l.data->'checks','[]'::jsonb)) c
 JOIN public.exploration_nodes n ON n.exploration_id=t.id AND n.revision=t.revision AND n.kind='fact' AND n.state='confirmed'
 WHERE c->>'status'='ok' AND c ? 'receipt_id' AND coalesce(n.payload->'receipt_ids','[]'::jsonb) @> jsonb_build_array(c->'receipt_id')
 ), recalled AS (
 SELECT u.version_id,count(*) AS recalls FROM public.knowledge_uses u JOIN current_task t ON t.id=u.exploration_id AND t.project_id=u.project_id AND t.revision=u.revision
 GROUP BY u.version_id
 ), feedback AS (
 SELECT f.*, (u.id IS NOT NULL AND n.id IS NOT NULL AND a.state='done') AS grounded,
 (u.id IS NOT NULL AND n.id IS NOT NULL AND a.state='running') AS provisional
 FROM public.knowledge_feedback f JOIN current_task t ON t.id=f.exploration_id AND t.project_id=f.project_id AND (f.revision=t.revision OR f.revision IS NULL)
 LEFT JOIN public.knowledge_uses u ON u.id=f.recall_use_id AND u.project_id=f.project_id AND u.version_id=f.version_id AND u.exploration_id=t.id AND u.revision=t.revision
 LEFT JOIN public.exploration_nodes n ON n.exploration_id=t.id AND n.revision=t.revision AND n.id=f.fact_id AND n.kind='fact' AND n.state='confirmed'
 LEFT JOIN public.exploration_attempts a ON a.id=n.attempt_id AND a.exploration_id=t.id AND a.revision=t.revision
 WHERE f.kind<>'recalled'
 ), by_version AS (
 SELECT f.version_id,count(*) FILTER(WHERE f.kind='cited') AS reported,
 count(*) FILTER(WHERE f.kind='cited' AND grounded) AS cited,
 count(*) FILTER(WHERE f.kind='cited' AND provisional) AS provisional,
 count(*) FILTER(WHERE f.kind='cited' AND grounded AND f.fact_id IN (SELECT fact_id FROM metric_facts)) AS linked,
 count(*) FILTER(WHERE f.kind IN ('conflict','correction') AND grounded) AS corrections,
 count(*) FILTER(WHERE f.kind IN ('conflict','correction') AND f.candidate_id IS NOT NULL AND EXISTS(SELECT FROM public.knowledge_versions k WHERE k.project_id=f.project_id AND k.id=f.candidate_id AND k.state='pending')) AS pending_corrections
 FROM feedback f GROUP BY f.version_id
 ), details AS (
 SELECT k.id,k.subject,k.predicate,k.category,coalesce(r.recalls,0) AS recalls,coalesce(v.reported,0) AS reported,coalesce(v.cited,0) AS cited,coalesce(v.provisional,0) AS provisional,
 coalesce(v.linked,0) AS linked,coalesce(v.corrections,0) AS corrections,coalesce(v.pending_corrections,0) AS pending_corrections
 FROM (SELECT version_id FROM recalled UNION SELECT version_id FROM by_version) ids
 JOIN public.knowledge_live k ON k.id=ids.version_id AND k.project_id=$1
 LEFT JOIN recalled r ON r.version_id=k.id LEFT JOIN by_version v ON v.version_id=k.id
 )
 SELECT jsonb_build_object('task',t.id,'revision',t.revision,'current_revision',t.current_revision,'revisions',(SELECT jsonb_agg(revision ORDER BY revision DESC) FROM revisions),'task_status',t.status,'research_version',(SELECT id FROM latest),
 'recalled_versions',(SELECT count(*) FROM details WHERE recalls>0),
 'cited_versions',(SELECT count(*) FROM details WHERE cited>0),
 'linked_versions',(SELECT count(*) FROM details WHERE linked>0),
 'corrections',(SELECT coalesce(sum(corrections),0) FROM details),
 'pending_corrections',(SELECT coalesce(sum(pending_corrections),0) FROM details),
 'rows',(SELECT coalesce(jsonb_agg(to_jsonb(d) ORDER BY d.linked DESC,d.cited DESC,d.recalls DESC,d.id),'[]') FROM details d),
 'feedback',(SELECT coalesce(jsonb_agg(jsonb_build_object('id',f.id,'version_id',f.version_id,'kind',f.kind,'fact_id',f.fact_id,'conclusion',f.conclusion,'reason',f.reason,'correction',f.correction,'candidate_id',f.candidate_id,'operator',f.operator,'recall_use_id',f.recall_use_id,'attempt_id',f.attempt_id,'grounded',f.grounded,'provisional',f.provisional) ORDER BY f.id DESC),'[]') FROM (SELECT * FROM feedback ORDER BY id DESC LIMIT 100) f)
 ) FROM current_task t`, project, task, revision).Scan(&out)
	return out, err
}
