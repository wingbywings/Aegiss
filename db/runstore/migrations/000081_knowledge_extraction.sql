-- Jobs contain no prompts or source text. Reopening a task fences the previous lease.
CREATE TABLE IF NOT EXISTS public.knowledge_extractions (
 task bigint PRIMARY KEY REFERENCES public.explorations(id) ON DELETE CASCADE,
 project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
 revision bigint NOT NULL,
 automatic boolean NOT NULL,
 state text NOT NULL CHECK(state IN ('queued','running','done','failed','cancelled')),
 attempts integer NOT NULL DEFAULT 0,
 lease bigint NOT NULL DEFAULT 0,
 available_at timestamptz NOT NULL DEFAULT now(),
 fingerprint text NOT NULL DEFAULT '',
 added integer NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS knowledge_extraction_ready ON public.knowledge_extractions(available_at)
 WHERE state IN ('queued','running');

-- The draft is only a form suggestion. Sources follow every approved successor.
ALTER TABLE public.knowledge_versions
 ADD COLUMN IF NOT EXISTS extraction_sources jsonb,
 ADD COLUMN IF NOT EXISTS extraction_draft jsonb;
CREATE INDEX IF NOT EXISTS knowledge_extraction_task ON public.knowledge_versions(project_id,source_task)
 WHERE extraction_sources IS NOT NULL;

CREATE OR REPLACE FUNCTION public.knowledge_sources_valid(p bigint,t bigint,refs jsonb) RETURNS boolean
LANGUAGE sql STABLE PARALLEL SAFE AS $$
 SELECT refs IS NULL OR (t IS NOT NULL AND jsonb_array_length(refs)>0 AND NOT EXISTS (
 SELECT FROM jsonb_to_recordset(refs) r(kind text,id bigint,revision bigint,digest text)
 WHERE NOT CASE WHEN r.kind='research' THEN EXISTS (
   SELECT FROM public.research_versions v WHERE v.project_id=p AND v.exploration_id=t
     AND v.revision=r.revision AND v.id=r.id AND v.digest=r.digest
     AND v.withdrawn_at IS NULL AND v.status IN ('validated','accepted','confirmed'))
 ELSE EXISTS (
   SELECT FROM public.exploration_nodes n JOIN public.explorations e ON e.id=n.exploration_id
    WHERE e.project_id=p AND e.id=t AND n.id=r.id AND n.revision=r.revision
     AND n.kind='fact' AND n.state='confirmed'
     AND (n.attempt_id=0 OR EXISTS(SELECT FROM public.exploration_attempts a WHERE a.id=n.attempt_id AND a.state='done'))
     AND (r.kind<>'report' OR (n.payload->>'delivery_sha256'=r.digest AND NOT EXISTS (
        SELECT FROM public.domain_artifacts a WHERE a.project_id=p AND a.source_task=t
          AND a.digest=r.digest AND a.withdrawn_at IS NOT NULL))))
 END))
$$;

CREATE OR REPLACE VIEW public.knowledge_live AS
WITH classified AS NOT MATERIALIZED (
 SELECT k.id,k.project_id,k.prior,k.version,coalesce(s.aligned_id,k.subject_id) AS subject_id,
        coalesce(o.aligned_id,k.object_id) AS object_id,k.predicate,k.category,k.body,k.applies,k.evidence,
        k.expires_at,k.source_task,k.source_node,k.artifact_id,k.state,k.created_at,k.decided_at,k.features,
        s.kind,s.label AS subject,o.kind AS object_kind,o.label AS object,
        CASE WHEN k.state IN ('pending','verified') AND k.extraction_sources IS NOT NULL AND NOT public.knowledge_sources_valid(k.project_id,k.source_task,k.extraction_sources) THEN 'invalid'
             WHEN k.state<>'verified' THEN k.state
             WHEN k.category='exception' THEN 'private'
             WHEN k.expires_at<=now() THEN 'expired'
             WHEN k.starts_at>now() THEN 'scheduled'
             WHEN a.withdrawn_at IS NOT NULL OR
                 (k.source_node IS NOT NULL AND (n.state<>'confirmed' OR n.kind<>'fact')) THEN 'invalid'
             ELSE 'active' END AS availability,
        k.scope,k.starts_at,public.knowledge_key('relation',k.predicate) AS relation_key,
        k.scope - ARRAY['task_types','scenarios','operations'] AS conditions
 FROM public.knowledge_versions k
 LEFT JOIN public.knowledge_entities s ON (s.project_id,s.id)=(k.project_id,k.subject_id)
 LEFT JOIN public.knowledge_entities o ON (o.project_id,o.id)=(k.project_id,k.object_id)
 LEFT JOIN public.domain_artifacts a ON (a.project_id,a.id)=(k.project_id,k.artifact_id)
 LEFT JOIN public.exploration_nodes n ON (n.exploration_id,n.id)=(k.source_task,k.source_node)
)
SELECT k.id,k.project_id,k.prior,k.version,k.subject_id,k.object_id,k.predicate,k.category,k.body,k.applies,k.evidence,
       k.expires_at,k.source_task,k.source_node,k.artifact_id,k.state,k.created_at,k.decided_at,k.features,
       k.kind,k.subject,k.object_kind,k.object,k.availability,
 CASE WHEN k.availability='active' AND EXISTS (
    SELECT 1 FROM classified x
    WHERE x.project_id=k.project_id AND x.subject_id=k.subject_id AND x.availability='active'
      AND x.relation_key=k.relation_key AND x.conditions=k.conditions
      AND (lower(x.applies)=lower(k.applies) OR x.applies='' OR k.applies='')
      AND (x.body,x.object_id) IS DISTINCT FROM (k.body,k.object_id)
 ) THEN 'conflict' ELSE k.availability END AS status,
 k.scope,k.starts_at,k.relation_key,k.conditions
FROM classified k;
