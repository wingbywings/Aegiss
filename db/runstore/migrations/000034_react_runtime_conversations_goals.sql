CREATE TABLE public.explorations (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    task_id bigint REFERENCES public.tasks(id) ON DELETE SET NULL,
    description text NOT NULL DEFAULT '',
    goal text NOT NULL,
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'achieved', 'failed', 'cancelled', 'paused')),
    round_no bigint NOT NULL DEFAULT 0,
    summary text NOT NULL DEFAULT '',
    max_workers integer NOT NULL DEFAULT 3 CHECK (max_workers BETWEEN 1 AND 16),
    deadline_unix bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_explorations_project_status ON public.explorations (project_id, status, id DESC);

CREATE TABLE public.exploration_nodes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('begin', 'goal', 'intent', 'fact', 'hint', 'digest')),
    payload jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(payload) = 'object'),
    priority integer NOT NULL DEFAULT 0,
    state text NOT NULL DEFAULT 'open',
    origin text NOT NULL DEFAULT '',
    owner text NOT NULL DEFAULT '',
    blocked_reason text NOT NULL DEFAULT '',
    delete_reason text NOT NULL DEFAULT '',
    cold_since_round bigint,
    content_version integer NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    CONSTRAINT ck_exp_node_state CHECK (
        (kind = 'begin'  AND state IN ('open')) OR
        (kind = 'intent' AND state IN ('open', 'running', 'paused', 'done', 'blocked', 'exhausted', 'stopped', 'deleted')) OR
        (kind = 'goal'   AND state IN ('open', 'met', 'abandoned')) OR
        (kind = 'fact'   AND state IN ('confirmed', 'dismissed', 'origin')) OR
        (kind = 'hint'   AND state IN ('active', 'consumed')) OR
        (kind = 'digest' AND state IN ('active', 'superseded'))
    )
);

CREATE INDEX idx_exp_nodes_exp_kind ON public.exploration_nodes (exploration_id, kind, state, priority DESC, id ASC);

CREATE TABLE public.exploration_edges (
    exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
    src_id bigint NOT NULL REFERENCES public.exploration_nodes(id) ON DELETE CASCADE,
    dst_id bigint NOT NULL REFERENCES public.exploration_nodes(id) ON DELETE CASCADE,
    rel text NOT NULL CHECK (rel IN ('spawns', 'derived_from', 'yields', 'proves', 'covers')),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (exploration_id, src_id, rel, dst_id),
    CONSTRAINT ck_exp_edge_noself CHECK (src_id <> dst_id)
);

CREATE INDEX idx_exp_edges_dst ON public.exploration_edges (dst_id, rel);

CREATE TABLE public.task_constraints (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
    mode text NOT NULL CHECK (mode IN ('allow', 'deny')),
    rule text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_task_constraints_exp ON public.task_constraints (exploration_id, id ASC);

CREATE TABLE public.task_activities (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
    intent_id bigint REFERENCES public.exploration_nodes(id) ON DELETE SET NULL,
    worker text NOT NULL DEFAULT '',
    kind text NOT NULL DEFAULT '',
    tool text NOT NULL DEFAULT '',
    tool_use_id text NOT NULL DEFAULT '',
    is_error boolean NOT NULL DEFAULT false,
    summary text NOT NULL DEFAULT '',
    detail text NOT NULL DEFAULT '',
    input_tokens integer,
    output_tokens integer,
    cache_read_tokens integer,
    cache_write_tokens integer,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_task_activities_exp ON public.task_activities (exploration_id, id ASC);

CREATE TABLE public.conversations (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint REFERENCES public.projects(id) ON DELETE CASCADE,
    agent_key text NOT NULL DEFAULT 'assistant',
    title text NOT NULL DEFAULT '',
    llm_profile_id bigint REFERENCES public.llm_profiles(id) ON DELETE SET NULL,
    sandbox_scope text NOT NULL DEFAULT '',
    sandbox_owner_id text NOT NULL DEFAULT '',
    pinned_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_conversations_project ON public.conversations (project_id, updated_at DESC);

CREATE TABLE public.conversation_activities (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    conversation_id bigint NOT NULL REFERENCES public.conversations(id) ON DELETE CASCADE,
    worker text NOT NULL DEFAULT '',
    kind text NOT NULL DEFAULT '',
    tool text NOT NULL DEFAULT '',
    tool_use_id text NOT NULL DEFAULT '',
    is_error boolean NOT NULL DEFAULT false,
    summary text NOT NULL DEFAULT '',
    detail text NOT NULL DEFAULT '',
    input_tokens integer,
    output_tokens integer,
    cache_read_tokens integer,
    cache_write_tokens integer,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_conv_activities_conv ON public.conversation_activities (conversation_id, id ASC);

CREATE TABLE public.side_question_sessions (
    session_key text PRIMARY KEY,
    conversation_id bigint REFERENCES public.conversations(id) ON DELETE CASCADE,
    exploration_id bigint REFERENCES public.explorations(id) ON DELETE CASCADE,
    intent_id bigint REFERENCES public.exploration_nodes(id) ON DELETE CASCADE,
    run_id bigint NOT NULL DEFAULT 0,
    version bigint NOT NULL DEFAULT 0,
    snapshot jsonb NOT NULL DEFAULT '{}',
    memory jsonb NOT NULL DEFAULT '{}',
    generation bigint NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (
        (conversation_id IS NOT NULL AND exploration_id IS NULL AND intent_id IS NULL) OR
        (conversation_id IS NULL AND exploration_id IS NOT NULL)
    )
);

CREATE INDEX idx_side_sessions_conv ON public.side_question_sessions (conversation_id);
CREATE INDEX idx_side_sessions_exp ON public.side_question_sessions (exploration_id);

CREATE TABLE public.side_question_requests (
    id text PRIMARY KEY,
    ordinal bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
    session_key text NOT NULL REFERENCES public.side_question_sessions(session_key) ON DELETE CASCADE,
    generation bigint NOT NULL DEFAULT 0,
    client_id text NOT NULL,
    question text NOT NULL,
    answer text NOT NULL DEFAULT '',
    status text NOT NULL CHECK (status IN ('running', 'completed', 'failed', 'cancelled', 'interrupted')),
    error text NOT NULL DEFAULT '',
    model jsonb NOT NULL DEFAULT '{}',
    context_info jsonb NOT NULL DEFAULT '{}',
    snapshot_at timestamptz NOT NULL DEFAULT now(),
    sequence bigint NOT NULL DEFAULT 0,
    usage jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (session_key, generation, client_id)
);

CREATE UNIQUE INDEX idx_side_req_running ON public.side_question_requests (session_key) WHERE status = 'running';
CREATE INDEX idx_side_req_history ON public.side_question_requests (session_key, ordinal DESC);

CREATE TABLE public.server_logs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    level text NOT NULL DEFAULT 'info',
    tag text NOT NULL DEFAULT '',
    text text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_server_logs_id ON public.server_logs (id DESC);
