CREATE TABLE public.system_meta (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    product text NOT NULL,
    instance_id uuid NOT NULL DEFAULT gen_random_uuid()
);

INSERT INTO public.system_meta(product) VALUES ('aegiss');

CREATE TABLE public.schema_migrations (
    version integer PRIMARY KEY,
    checksum text NOT NULL,
    applied_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE public.accounts (
    id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    password_hash bytea NOT NULL
);

CREATE TABLE public.auth_sessions (
    token_hash bytea PRIMARY KEY,
    account_id smallint NOT NULL REFERENCES public.accounts(id),
    expires_at timestamptz NOT NULL
);
CREATE INDEX auth_sessions_by_expiry ON public.auth_sessions(expires_at);

CREATE TABLE public.projects (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
    kind text NOT NULL CHECK (kind IN ('standard', 'temporary')),
    revision integer NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE public.tasks (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    revision integer NOT NULL DEFAULT 1,
    state text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'active', 'archived')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, id)
);

CREATE TABLE public.task_revisions (
    project_id bigint NOT NULL,
    task_id bigint NOT NULL,
    revision integer NOT NULL CHECK (revision > 0),
    definition jsonb NOT NULL CHECK (jsonb_typeof(definition) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, task_id, revision),
    FOREIGN KEY (project_id, task_id) REFERENCES public.tasks(project_id, id)
);

ALTER TABLE public.tasks ADD CONSTRAINT task_current_revision
    FOREIGN KEY (project_id, id, revision)
    REFERENCES public.task_revisions(project_id, task_id, revision)
    DEFERRABLE INITIALLY DEFERRED;

CREATE TABLE public.uploads (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    path text NOT NULL,
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    UNIQUE (project_id, id)
);

CREATE TABLE public.runs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    task_id bigint NOT NULL,
    task_revision integer NOT NULL,
    state text NOT NULL DEFAULT 'queued' CHECK (state IN (
        'queued', 'planning', 'running', 'waiting', 'awaiting_input',
        'awaiting_approval', 'evaluating', 'blocked', 'paused', 'completed',
        'partial', 'failed', 'cancelled'
    )),
    generation bigint NOT NULL DEFAULT 1 CHECK (generation > 0),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    last_seq bigint NOT NULL DEFAULT 1 CHECK (last_seq > 0),
    desired_state text CHECK (desired_state IN ('paused', 'cancelled')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, id),
    FOREIGN KEY (project_id, task_id, task_revision)
        REFERENCES public.task_revisions(project_id, task_id, revision)
);
CREATE INDEX runs_by_task ON public.runs(project_id, task_id, id);

CREATE TABLE public.run_inputs (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    upload_id bigint NOT NULL,
    snapshot jsonb NOT NULL,
    PRIMARY KEY (project_id, run_id, upload_id),
    FOREIGN KEY (project_id, run_id) REFERENCES public.runs(project_id, id),
    FOREIGN KEY (project_id, upload_id) REFERENCES public.uploads(project_id, id)
);

CREATE TABLE public.run_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    seq bigint NOT NULL CHECK (seq > 0),
    revision bigint NOT NULL CHECK (revision > 0),
    kind text NOT NULL,
    payload jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, run_id, seq),
    FOREIGN KEY (project_id, run_id) REFERENCES public.runs(project_id, id)
);

CREATE TABLE public.outbox (
    event_id bigint PRIMARY KEY REFERENCES public.run_events(id),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE public.request_keys (
    project_id bigint REFERENCES public.projects(id),
    account_id smallint NOT NULL REFERENCES public.accounts(id),
    action text NOT NULL,
    key text NOT NULL,
    request_hash bytea NOT NULL,
    effect_id bigint,
    UNIQUE NULLS NOT DISTINCT (project_id, account_id, action, key)
);
