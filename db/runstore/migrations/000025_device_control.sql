CREATE TABLE public.device_sessions (
    project_id bigint PRIMARY KEY REFERENCES public.projects(id),
    run_id bigint NOT NULL,
    binding text NOT NULL,
    opened_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id)
);

CREATE TABLE public.device_operations (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    run_revision bigint NOT NULL,
    binding text NOT NULL,
    actor text NOT NULL CHECK (actor IN ('automation','manual')),
    owner bytea NOT NULL,
    control text NOT NULL,
    expected_revision bigint NOT NULL,
    operation_key text NOT NULL UNIQUE,
    status text NOT NULL CHECK (status IN ('prepared','executing','unknown','applied','not_applied')),
    receipt jsonb,
    expires_at timestamptz NOT NULL,
    dispatched_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id)
);
CREATE UNIQUE INDEX device_operation_fence ON public.device_operations(project_id) WHERE status IN ('executing','unknown');
CREATE INDEX device_operations_run ON public.device_operations(project_id,run_id,id);
