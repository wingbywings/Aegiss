CREATE TABLE public.domain_profiles (
    project_id bigint PRIMARY KEY REFERENCES public.projects(id) ON DELETE CASCADE,
    description text NOT NULL DEFAULT '',
    goal text NOT NULL DEFAULT '',
    rules text NOT NULL DEFAULT '',
    catalog_http boolean NOT NULL DEFAULT false,
    catalog_stdio boolean NOT NULL DEFAULT false,
    revision integer NOT NULL DEFAULT 1
);

-- Credentials stay on the definition. A binding contains no connection secret.
ALTER TABLE public.mcp_servers ADD UNIQUE(id,name);
CREATE TABLE public.domain_mcp_bindings (
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    server_id bigint NOT NULL,
    name text NOT NULL,
    visible_agents jsonb NOT NULL CHECK (jsonb_typeof(visible_agents)='array'),
    enabled boolean NOT NULL,
    tools_cache jsonb NOT NULL DEFAULT '[]',
    stamp uuid NOT NULL DEFAULT gen_random_uuid(),
    PRIMARY KEY(project_id,server_id),
    UNIQUE(project_id,name),
    FOREIGN KEY(server_id,name) REFERENCES public.mcp_servers(id,name) ON UPDATE CASCADE ON DELETE CASCADE
);
-- v37 omitted roles and [] both meant visible to all. Preserve known chat roles as well.
UPDATE public.mcp_servers m SET visible_agents=(
    SELECT jsonb_agg(role ORDER BY role) FROM (
        SELECT unnest(ARRAY['assistant','mainagent','planner','worker']) AS role
        UNION SELECT agent_key FROM public.conversations WHERE project_id=m.project_id OR m.project_id IS NULL
    ) roles
) WHERE visible_agents='[]';
INSERT INTO public.domain_mcp_bindings(project_id,server_id,name,visible_agents,enabled,tools_cache)
    SELECT project_id,id,name,visible_agents,enabled,tools_cache FROM public.mcp_servers WHERE project_id IS NOT NULL;
CREATE TABLE public.domain_mcp_calls (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    server_id bigint NOT NULL, tool text NOT NULL, role text NOT NULL,
    exploration_id bigint, conversation_id bigint,
    status text NOT NULL CHECK(status IN ('running','ok','failed','denied')),
    created_at timestamptz NOT NULL DEFAULT now(), finished_at timestamptz,
    CHECK(num_nonnulls(exploration_id,conversation_id)=1)
);
CREATE INDEX domain_calls_recent ON public.domain_mcp_calls(project_id,id DESC);

-- Published bytes and receipt are committed together and included in encrypted backups.
ALTER TABLE public.explorations ADD UNIQUE(project_id,id);
CREATE TABLE public.domain_artifacts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    source_task bigint, source_path text NOT NULL,
    name text NOT NULL, summary text NOT NULL,
    version integer NOT NULL CHECK(version>0),
    content bytea NOT NULL CHECK(octet_length(content)<=33554432),
    digest text NOT NULL CHECK(digest=encode(sha256(content),'hex')),
    created_at timestamptz NOT NULL DEFAULT now(), withdrawn_at timestamptz,
    UNIQUE(project_id,name,version), UNIQUE(project_id,id),
    FOREIGN KEY(project_id,source_task) REFERENCES public.explorations(project_id,id)
);
CREATE TABLE public.domain_references (
    project_id bigint NOT NULL,
    exploration_id bigint NOT NULL,
    artifact_id bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(project_id,exploration_id,artifact_id),
    FOREIGN KEY(project_id,exploration_id) REFERENCES public.explorations(project_id,id) ON DELETE CASCADE,
    FOREIGN KEY(project_id,artifact_id) REFERENCES public.domain_artifacts(project_id,id)
);
