ALTER TABLE public.explorations ADD COLUMN IF NOT EXISTS revision bigint NOT NULL DEFAULT 1;
ALTER TABLE public.exploration_nodes ADD COLUMN IF NOT EXISTS revision bigint NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS attempt_id bigint NOT NULL DEFAULT 0;
ALTER TABLE public.task_activities ADD COLUMN IF NOT EXISTS attempt_id bigint NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS exploration_open_cursor ON public.explorations(id) WHERE status='open';
CREATE INDEX IF NOT EXISTS exploration_revision_nodes ON public.exploration_nodes(exploration_id,revision,kind,state,id);

-- Keep the superseded graph (including its proof edges) for history.
CREATE TABLE IF NOT EXISTS public.exploration_revisions (
    exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
    revision bigint NOT NULL,
    goal text NOT NULL,
    description text NOT NULL,
    inputs jsonb NOT NULL,
    constraints jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(exploration_id,revision)
);
CREATE TABLE IF NOT EXISTS public.exploration_attempts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
    revision bigint NOT NULL,
    intent_id bigint NOT NULL REFERENCES public.exploration_nodes(id) ON DELETE CASCADE,
    owner text NOT NULL,
    state text NOT NULL DEFAULT 'running',
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    finished_at timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS one_running_attempt ON public.exploration_attempts(intent_id) WHERE state='running';
CREATE INDEX IF NOT EXISTS attempts_by_task ON public.exploration_attempts(exploration_id,id);
CREATE TABLE IF NOT EXISTS public.execution_receipts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
    revision bigint NOT NULL,
    attempt_id bigint NOT NULL REFERENCES public.exploration_attempts(id) ON DELETE CASCADE,
    tool text NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','ok','failed','unknown')),
    target text NOT NULL DEFAULT '',
    digest text NOT NULL DEFAULT '',
    size_bytes bigint NOT NULL DEFAULT 0,
    exit_code integer,
    http_status integer,
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    finished_at timestamptz
);
CREATE INDEX IF NOT EXISTS receipts_by_attempt ON public.execution_receipts(attempt_id,id);
CREATE INDEX IF NOT EXISTS receipts_by_task ON public.execution_receipts(exploration_id,revision,id);
CREATE TABLE IF NOT EXISTS public.exploration_deliveries (
    exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
    revision bigint NOT NULL,
    goal_id bigint NOT NULL REFERENCES public.exploration_nodes(id) ON DELETE CASCADE,
    fact_id bigint NOT NULL REFERENCES public.exploration_nodes(id) ON DELETE CASCADE,
    name text NOT NULL,
    digest text NOT NULL,
    content bytea NOT NULL,
    PRIMARY KEY(exploration_id,goal_id,fact_id)
);
