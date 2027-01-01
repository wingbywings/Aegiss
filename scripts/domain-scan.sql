-- Private input for scan-domain.py. Pipe directly, as rows include relative paths.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL statement_timeout = '30s';
SELECT json_build_object('type','domain','id',p.id,'instance',m.instance_id,
 'at',now(),'knowledge',(SELECT count(*) FROM knowledge_versions WHERE project_id=p.id),
 'legacy_uploads',(SELECT count(*) FROM uploads WHERE project_id=p.id),
 'legacy_tasks',(SELECT count(*) FROM tasks WHERE project_id=p.id))
FROM projects p CROSS JOIN system_meta m
WHERE p.id=:'project'::bigint AND m.singleton AND m.product='aegiss';

SELECT json_build_object('type','task','id',id,'status',status,'revision',revision,
 'handoff',handoff IS NOT NULL,'dependencies',dependencies,'imports',artifact_imports)
FROM explorations WHERE project_id=:'project'::bigint;
SELECT json_build_object('type','chat','id',id) FROM conversations WHERE project_id=:'project'::bigint;

-- Send only file metadata. Treat a withdrawn or protected digest as excluded
-- even if the same bytes have a second name.
SELECT json_build_object('type','artifact','id',a.id,'task',a.source_task,
 'path',a.source_path,'name',a.name,'digest',a.digest,'size',octet_length(a.content),
 'reason',CASE WHEN a.kind='wallet' THEN 'wallet'
   WHEN a.withdrawn_at IS NOT NULL THEN 'withdrawn'
   WHEN substring(a.content FROM 1 FOR 6)=convert_to('BGWKEY','UTF8')
   OR EXISTS (SELECT FROM domain_artifact_history h WHERE h.project_id=a.project_id
              AND h.artifact_id=a.id AND h.excluded IN ('sensitive-content','sensitive-metadata')) THEN 'sensitive' END)
FROM domain_artifacts a WHERE a.project_id=:'project'::bigint;
SELECT json_build_object('type','delivery','task',d.exploration_id,'rev',d.revision,
 'path',d.name,'digest',d.digest,'size',octet_length(d.content))
FROM exploration_deliveries d JOIN explorations e ON e.id=d.exploration_id
WHERE e.project_id=:'project'::bigint;

SELECT json_build_object('type','revision','task',r.exploration_id,
 'dependencies',r.inputs->'dependencies','imports',r.inputs->'artifact_imports',
 'refs',r.inputs->'artifacts')
FROM exploration_revisions r JOIN explorations e ON e.id=r.exploration_id
WHERE e.project_id=:'project'::bigint;
SELECT json_build_object('type','reference','task',r.exploration_id,'id',r.artifact_id)
FROM domain_references r WHERE r.project_id=:'project'::bigint AND r.unpinned_at IS NULL;
SELECT json_build_object('type','acceptance','task',n.exploration_id,
 'path',n.payload#>>'{acceptance,file}','id',n.payload#>>'{acceptance,artifact_id}')
FROM exploration_nodes n JOIN explorations e ON e.id=n.exploration_id
WHERE e.project_id=:'project'::bigint AND n.kind='goal'
 AND (n.payload->'acceptance') ?| ARRAY['file','artifact_id'];

SELECT json_build_object('type','attachments','task',a.exploration_id,'files',a.detail::jsonb)
FROM task_activities a JOIN explorations e ON e.id=a.exploration_id
WHERE e.project_id=:'project'::bigint AND a.kind='attachments' AND a.worker='human';
SELECT json_build_object('type','report','task',a.exploration_id,
 'rev',coalesce(a.detail::jsonb->>'revision','1')::bigint,
 'path',a.detail::jsonb->>'name','digest',a.detail::jsonb->>'sha256')
FROM task_activities a JOIN explorations e ON e.id=a.exploration_id
WHERE e.project_id=:'project'::bigint AND a.kind='report_index' AND a.worker='system';

-- File operations are suggestions, never a complete dependency manifest.
SELECT json_build_object('type','receipt','task',r.exploration_id,'path',r.target)
FROM execution_receipts r JOIN explorations e ON e.id=r.exploration_id
WHERE e.project_id=:'project'::bigint AND r.state='ok'
 AND r.tool IN ('Read','Write','Edit','MultiEdit') AND r.target<>''
 AND r.target NOT LIKE 'artifact:%'
GROUP BY r.exploration_id,r.target;
COMMIT;
SELECT json_build_object('type','end','id',:'project'::bigint);
