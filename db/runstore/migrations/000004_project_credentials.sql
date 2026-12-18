CREATE TABLE public.project_credentials (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    purpose text NOT NULL CHECK (purpose ~ '^[a-z0-9][a-z0-9_.-]{0,63}$'),
    ciphertext bytea,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    revoked_at timestamptz,
    UNIQUE (project_id,id),
    UNIQUE (project_id,name),
    CHECK ((revoked_at IS NULL) = (ciphertext IS NOT NULL))
);
