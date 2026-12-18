package runstore

import "context"

func (s *AegissStore) ProjectSummary(ctx context.Context, project int64) ([]byte, error) {
	var body []byte
	err := s.pool.QueryRowContext(ctx, `SELECT jsonb_build_object(
		'format','aegiss.project.summary.v1',
		'project',jsonb_build_object('id',p.id::text,'name',p.name,'kind',p.kind,'revision',p.revision),
		'limit_per_collection',50,
		'tasks',COALESCE((SELECT jsonb_agg(o) FROM (
			SELECT t.id::text AS id,t.revision,t.state,tr.definition->>'goal' AS goal
			FROM public.tasks t JOIN public.task_revisions tr
			ON (t.project_id,t.id,t.revision)=(tr.project_id,tr.task_id,tr.revision)
			WHERE t.project_id=p.id ORDER BY t.id DESC LIMIT 50
		) o),'[]'::jsonb),
		'runs',COALESCE((SELECT jsonb_agg(o) FROM (
			SELECT r.id::text AS id,r.task_id::text AS task_id,r.task_revision,r.state,r.last_seq
			FROM public.runs r WHERE r.project_id=p.id ORDER BY r.id DESC LIMIT 50
		) o),'[]'::jsonb),
		'skills',COALESCE((SELECT jsonb_agg(o) FROM (
			SELECT c.id::text AS id,c.manifest->>'name' AS name,c.manifest->>'version' AS version,
				c.archive_sha256 AS sha256,c.review_state
			FROM public.skill_candidates c WHERE EXISTS (
 SELECT 1 FROM public.agent_trace t WHERE t.project_id=p.id AND t.kind IN ('skill.pinned','skill.guidance') AND t.reference=c.id::text
 ) ORDER BY c.id DESC LIMIT 50
		) o),'[]'::jsonb)
	) FROM public.projects p WHERE p.id=$1`, project).Scan(&body)
	return body, err
}
