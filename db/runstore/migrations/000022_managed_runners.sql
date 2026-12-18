CREATE TABLE public.runner_invites (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    label text NOT NULL,
    token_hash bytea NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL,
    used_at timestamptz
);

CREATE TABLE public.managed_runners (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    label text NOT NULL,
    token_hash bytea NOT NULL UNIQUE,
    hello jsonb NOT NULL,
    last_seen timestamptz NOT NULL DEFAULT clock_timestamp(),
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,id)
);

CREATE TABLE public.managed_operations (
    project_id bigint NOT NULL,
    runner_id bigint,
    run_id bigint NOT NULL,
    attempt_id bigint NOT NULL REFERENCES public.run_attempts(id),
    generation bigint NOT NULL,
    operation text PRIMARY KEY,
    digest text NOT NULL,
    operation_ref jsonb NOT NULL,
    request bytea,
    state text NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','leased','completed','expired')),
    lease int NOT NULL DEFAULT 0,
    lease_until timestamptz,
    expires_at timestamptz NOT NULL,
    receipt jsonb,
    receipt_sha256 text,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id),
    FOREIGN KEY(project_id,runner_id) REFERENCES public.managed_runners(project_id,id),
    CHECK((state='leased')=(lease_until IS NOT NULL))
);
CREATE INDEX runner_ready_operations ON public.managed_operations(project_id,created_at) WHERE state IN ('queued','leased');
CREATE INDEX runner_project_nodes ON public.managed_runners(project_id,last_seen) WHERE revoked_at IS NULL;
