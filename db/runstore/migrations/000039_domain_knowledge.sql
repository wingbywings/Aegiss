-- ReAct knowledge has its own provenance. Never interpret a Run as an exploration.
CREATE TABLE public.knowledge_settings (
    project_id bigint PRIMARY KEY REFERENCES public.projects(id) ON DELETE CASCADE,
    recall boolean NOT NULL DEFAULT true,
    extract boolean NOT NULL DEFAULT false,
    revision integer NOT NULL DEFAULT 1
);

CREATE TABLE public.knowledge_entities (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    kind text NOT NULL,
    label text NOT NULL,
    canonical text NOT NULL,
    UNIQUE(project_id,kind,canonical),
    UNIQUE(project_id,id)
);

ALTER TABLE public.exploration_nodes ADD UNIQUE(exploration_id,id);
CREATE TABLE public.knowledge_versions (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    prior bigint,
    version integer NOT NULL DEFAULT 1,
    subject_id bigint,
    object_id bigint,
    predicate text NOT NULL DEFAULT '',
    category text NOT NULL CHECK(category IN ('fact','convention','preference','decision','lesson','warning','exception')),
    body text NOT NULL,
    applies text NOT NULL DEFAULT '',
    evidence text NOT NULL,
    expires_at timestamptz,
    source_task bigint,
    source_node bigint,
    artifact_id bigint,
    state text NOT NULL CHECK(state IN ('pending','verified','rejected','withdrawn','superseded')),
    created_at timestamptz NOT NULL DEFAULT now(),
    decided_at timestamptz,
    features real[],
    UNIQUE(project_id,id),
    UNIQUE(prior),
    CHECK(source_node IS NULL OR source_task IS NOT NULL),
    CHECK(state <> 'verified' OR (subject_id IS NOT NULL AND predicate<>'' AND evidence<>'')),
    FOREIGN KEY(project_id,prior) REFERENCES public.knowledge_versions(project_id,id),
    FOREIGN KEY(project_id,subject_id) REFERENCES public.knowledge_entities(project_id,id),
    FOREIGN KEY(project_id,object_id) REFERENCES public.knowledge_entities(project_id,id),
    FOREIGN KEY(project_id,source_task) REFERENCES public.explorations(project_id,id),
    FOREIGN KEY(source_task,source_node) REFERENCES public.exploration_nodes(exploration_id,id),
    FOREIGN KEY(project_id,artifact_id) REFERENCES public.domain_artifacts(project_id,id)
);
CREATE UNIQUE INDEX knowledge_candidate_once ON public.knowledge_versions(source_node)
    WHERE prior IS NULL AND source_node IS NOT NULL;
CREATE INDEX knowledge_project ON public.knowledge_versions(project_id,id DESC);
CREATE INDEX knowledge_slot ON public.knowledge_versions(project_id,subject_id,lower(predicate)) WHERE state='verified';
CREATE INDEX knowledge_text ON public.knowledge_versions USING gin(to_tsvector('simple',predicate||' '||body)) WHERE state='verified';

-- Live projection. Expiry, conflicts and withdrawn sources affect every read path.
CREATE VIEW public.knowledge_live AS
WITH classified AS NOT MATERIALIZED (
    SELECT k.*,s.kind,s.label AS subject,o.kind AS object_kind,o.label AS object,
        CASE WHEN k.state<>'verified' THEN k.state
             WHEN k.category='exception' THEN 'private'
             WHEN k.expires_at<=now() THEN 'expired'
             WHEN a.withdrawn_at IS NOT NULL OR
                 (k.source_node IS NOT NULL AND (n.state<>'confirmed' OR n.kind<>'fact')) THEN 'invalid'
             ELSE 'active' END AS availability
    FROM public.knowledge_versions k
    LEFT JOIN public.knowledge_entities s ON (s.project_id,s.id)=(k.project_id,k.subject_id)
    LEFT JOIN public.knowledge_entities o ON (o.project_id,o.id)=(k.project_id,k.object_id)
    LEFT JOIN public.domain_artifacts a ON (a.project_id,a.id)=(k.project_id,k.artifact_id)
    LEFT JOIN public.exploration_nodes n ON (n.exploration_id,n.id)=(k.source_task,k.source_node)
)
SELECT k.*, CASE WHEN k.availability='active' AND EXISTS (
    SELECT 1 FROM classified x
    WHERE x.project_id=k.project_id AND x.subject_id=k.subject_id AND x.availability='active'
      AND lower(x.predicate)=lower(k.predicate)
      AND (lower(x.applies)=lower(k.applies) OR x.applies='' OR k.applies='')
      AND (x.body,x.object_id) IS DISTINCT FROM (k.body,k.object_id)
) THEN 'conflict' ELSE k.availability END AS status FROM classified k;

-- ASCII names are complete words (prod must not match nonprod).
-- Other labels, including CJK phrases, are matched literally, never as regexes.
CREATE FUNCTION public.knowledge_mentions(haystack text, needle text) RETURNS boolean
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
 SELECT CASE WHEN needle='' THEN false
   WHEN needle ~ '^[A-Za-z0-9_ ]+$' THEN
     lower(haystack) ~ ('(^|[^a-z0-9_])'||lower(needle)||'([^a-z0-9_]|$)')
   ELSE strpos(lower(haystack),lower(needle))>0 END
$$;

CREATE TABLE public.knowledge_uses (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    version_id bigint NOT NULL,
    exploration_id bigint,
    conversation_id bigint,
    role text NOT NULL,
    channel text NOT NULL CHECK(channel IN ('context','search')),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK(num_nonnulls(exploration_id,conversation_id)=1),
    FOREIGN KEY(project_id,version_id) REFERENCES public.knowledge_versions(project_id,id),
    FOREIGN KEY(project_id,exploration_id) REFERENCES public.explorations(project_id,id)
);
CREATE INDEX knowledge_usage ON public.knowledge_uses(project_id,version_id,id DESC);
CREATE INDEX knowledge_task_usage ON public.knowledge_uses(project_id,exploration_id,id DESC);
