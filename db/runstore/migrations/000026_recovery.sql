CREATE TABLE public.recovery_hold (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    source_instance uuid NOT NULL,
    backup_id text NOT NULL,
    restored_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    outbound_floor bigint NOT NULL,
    released_at timestamptz
);

CREATE TABLE public.retention_project_locks (
    project_id bigint PRIMARY KEY REFERENCES public.projects(id),
    reason text NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 500),
    locked_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE public.retention_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    run_id bigint NOT NULL,
    attempt_id bigint NOT NULL,
    staged_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    reclaimed_at timestamptz,
    UNIQUE(project_id,run_id,attempt_id),
    FOREIGN KEY(project_id,run_id,attempt_id) REFERENCES public.run_attempts(project_id,run_id,id)
);

ALTER TABLE public.evolution_bindings DROP CONSTRAINT evolution_bindings_check;
ALTER TABLE public.evolution_bindings ADD CONSTRAINT evolution_binding_source CHECK (
    ((local_candidate IS NULL)<>(publication_id IS NULL)) OR
    (revoked AND local_candidate IS NULL AND publication_id IS NULL)
);
