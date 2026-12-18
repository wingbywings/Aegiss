CREATE TABLE public.mcp_servers (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint REFERENCES public.projects(id) ON DELETE CASCADE,
    name text NOT NULL,
    transport text NOT NULL CHECK (transport IN ('stdio', 'http', 'sse')),
    url text NOT NULL DEFAULT '',
    command text NOT NULL DEFAULT '',
    args jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(args) = 'array'),
    env jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(env) = 'object'),
    insecure boolean NOT NULL DEFAULT false,
    enabled boolean NOT NULL DEFAULT true,
    visible_agents jsonb NOT NULL DEFAULT '["planner","worker","main"]' CHECK (jsonb_typeof(visible_agents) = 'array'),
    tools_cache jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(tools_cache) = 'array'),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (project_id, name)
);

CREATE TABLE public.custom_tools (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint REFERENCES public.projects(id) ON DELETE CASCADE,
    key text NOT NULL,
    description text NOT NULL DEFAULT '',
    schema jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(schema) = 'object'),
    agents jsonb NOT NULL DEFAULT '["worker"]' CHECK (jsonb_typeof(agents) = 'array'),
    enabled boolean NOT NULL DEFAULT true,
    kind text NOT NULL CHECK (kind IN ('command', 'script', 'http', 'shell')),
    exec jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(exec) = 'object'),
    deferred boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (project_id, key)
);

CREATE TABLE public.api_tokens (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint REFERENCES public.projects(id) ON DELETE CASCADE,
    name text NOT NULL,
    token_hash text NOT NULL UNIQUE,
    token_prefix text NOT NULL,
    scopes jsonb NOT NULL DEFAULT '["read"]' CHECK (jsonb_typeof(scopes) = 'array'),
    max_active_runs integer NOT NULL DEFAULT 0 CHECK (max_active_runs >= 0),
    expires_at timestamptz,
    revoked_at timestamptz,
    last_used_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE public.mcp_audit_log (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint REFERENCES public.projects(id) ON DELETE CASCADE,
    token_id bigint NOT NULL REFERENCES public.api_tokens(id) ON DELETE CASCADE,
    token_name text NOT NULL DEFAULT '',
    tool text NOT NULL,
    args text NOT NULL DEFAULT '',
    ok boolean NOT NULL DEFAULT false,
    result text NOT NULL DEFAULT '',
    remote_addr text NOT NULL DEFAULT '',
    duration_ms bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_mcp_audit_token ON public.mcp_audit_log (token_id, id DESC);
