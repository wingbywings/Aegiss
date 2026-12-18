-- Versioned ReAct capabilities. Historical Run evolution has separate keys.
CREATE TABLE public.method_settings (
 project_id bigint PRIMARY KEY REFERENCES public.projects(id) ON DELETE CASCADE,
 suggest boolean NOT NULL DEFAULT false,
 daily_calls integer NOT NULL DEFAULT 24 CHECK(daily_calls BETWEEN 0 AND 200),
 revision integer NOT NULL DEFAULT 1
);
CREATE TABLE public.method_versions (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 project_id bigint NOT NULL REFERENCES public.projects(id),
 kind text NOT NULL CHECK(kind IN ('skill','role','portable')),
 name text NOT NULL,
 role text NOT NULL,
 version integer NOT NULL,
 body jsonb NOT NULL,
 digest text NOT NULL,
 baseline bigint,
 generation bigint NOT NULL,
 origin bigint,
 state text NOT NULL DEFAULT 'draft' CHECK(state IN ('draft','testing','failed','passed','released','rejected','revoked','quarantined')),
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(project_id,id),
 UNIQUE(project_id,kind,name,version),
 UNIQUE(project_id,digest),
 FOREIGN KEY(project_id,baseline) REFERENCES public.method_versions(project_id,id)
);
CREATE TABLE public.method_heads (
 project_id bigint NOT NULL REFERENCES public.projects(id),
 kind text NOT NULL, name text NOT NULL,
 current_id bigint,
 generation bigint NOT NULL DEFAULT 0,
 PRIMARY KEY(project_id,kind,name),
 FOREIGN KEY(project_id,current_id) REFERENCES public.method_versions(project_id,id)
);
CREATE TABLE public.method_sources (
 project_id bigint NOT NULL,
 version_id bigint NOT NULL,
 exploration_id bigint NOT NULL,
 node_id bigint NOT NULL,
 knowledge_id bigint,
 artifact_id bigint,
 proof text NOT NULL,
 PRIMARY KEY(version_id,exploration_id),
 FOREIGN KEY(project_id,version_id) REFERENCES public.method_versions(project_id,id),
 FOREIGN KEY(project_id,exploration_id) REFERENCES public.explorations(project_id,id),
 FOREIGN KEY(exploration_id,node_id) REFERENCES public.exploration_nodes(exploration_id,id),
 FOREIGN KEY(project_id,knowledge_id) REFERENCES public.knowledge_versions(project_id,id),
 FOREIGN KEY(project_id,artifact_id) REFERENCES public.domain_artifacts(project_id,id)
);
CREATE TABLE public.method_checks (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, project_id bigint NOT NULL,
 version_id bigint NOT NULL, digest text NOT NULL, protocol text NOT NULL,
 model text NOT NULL, suite jsonb NOT NULL, suite_digest text NOT NULL,
 state text NOT NULL CHECK(state IN ('running','passed','failed','inconclusive')),
 reserved integer NOT NULL, report jsonb NOT NULL DEFAULT '{}',
 created_at timestamptz NOT NULL DEFAULT now(), finished_at timestamptz,
 FOREIGN KEY(project_id,version_id) REFERENCES public.method_versions(project_id,id)
);
CREATE INDEX method_check_history ON public.method_checks(project_id,version_id,id DESC);
CREATE TABLE public.method_snapshots (
 project_id bigint NOT NULL REFERENCES public.projects(id), owner text NOT NULL,
 versions bigint[] NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(project_id,owner)
);
CREATE TABLE public.method_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, project_id bigint NOT NULL,
 version_id bigint NOT NULL, action text NOT NULL, owner text NOT NULL DEFAULT '',
 actor text NOT NULL, detail text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(project_id,version_id) REFERENCES public.method_versions(project_id,id)
);
CREATE INDEX method_events_by_version ON public.method_events(project_id,version_id,id DESC);
CREATE INDEX method_events_by_owner ON public.method_events(project_id,owner,id DESC);

-- A positive example needs a proved goal with an observed, evidenced fact.
CREATE VIEW public.method_proofs AS
SELECT DISTINCT e.project_id,e.id AS exploration_id,n.id AS node_id,
 encode(sha256(convert_to(lower(btrim(n.payload->>'evidence')),'UTF8')),'hex') AS fingerprint,
 encode(sha256(convert_to(n.payload::text,'UTF8')),'hex') AS proof
FROM public.explorations e JOIN public.exploration_nodes n ON n.exploration_id=e.id
WHERE e.status='achieved' AND n.kind='fact' AND n.state='confirmed'
 AND coalesce(n.payload->>'confidence','') IN ('observed','')
 AND btrim(n.payload->>'evidence')<>'' AND EXISTS(
 SELECT 1 FROM public.exploration_edges x JOIN public.exploration_nodes goal
 ON goal.id=x.dst_id AND goal.exploration_id=x.exploration_id
 WHERE x.exploration_id=e.id AND x.src_id=n.id AND x.rel='proves' AND goal.kind='goal' AND goal.state='met');

CREATE VIEW public.method_health AS
SELECT v.*,
 NOT EXISTS (
 SELECT 1 FROM public.method_sources s
 LEFT JOIN public.method_proofs f ON (f.project_id,f.exploration_id,f.node_id)=(s.project_id,s.exploration_id,s.node_id)
 LEFT JOIN public.knowledge_live k ON k.project_id=s.project_id AND k.id=s.knowledge_id
 LEFT JOIN public.domain_artifacts a ON a.project_id=s.project_id AND a.id=s.artifact_id
 WHERE s.version_id=v.id AND (f.proof IS DISTINCT FROM s.proof
 OR (s.knowledge_id IS NOT NULL AND k.status IS DISTINCT FROM 'active') OR a.withdrawn_at IS NOT NULL))
 AND (coalesce(v.body->>'service','')='' OR EXISTS(
 SELECT 1 FROM public.domain_mcp_bindings b WHERE b.project_id=v.project_id
 AND b.name=v.body->>'service' AND b.enabled AND b.visible_agents ? v.role
 AND b.stamp::text=v.body->>'stamp'
 AND encode(sha256(convert_to(b.tools_cache::text,'UTF8')),'hex')=v.body->>'schema_hash'))
 AS healthy
FROM public.method_versions v;

CREATE VIEW public.method_live AS
SELECT v.* FROM public.method_health v WHERE v.healthy
 AND (v.origin IS NULL OR EXISTS(
 SELECT 1 FROM public.method_health src WHERE src.id=v.origin AND src.state='released' AND src.healthy
 AND (src.origin IS NULL OR EXISTS (SELECT 1 FROM public.method_health parent WHERE parent.id=src.origin AND parent.state='released' AND parent.healthy))
 ));


-- Do not apply newly published instructions retroactively to old work.
INSERT INTO public.method_snapshots(project_id,owner,versions)
SELECT project_id,'task/'||id,'{}'::bigint[] FROM public.explorations e
 WHERE e.round_no>0 OR EXISTS(SELECT 1 FROM public.task_activities a WHERE a.exploration_id=e.id)
UNION ALL
SELECT project_id,'chat/'||id,'{}'::bigint[] FROM public.conversations c
 WHERE project_id IS NOT NULL AND EXISTS(SELECT 1 FROM public.conversation_activities a WHERE a.conversation_id=c.id);
