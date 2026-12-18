ALTER TABLE public.runs ADD COLUMN plan_lease_until timestamptz;

CREATE INDEX runs_for_dispatch ON public.runs(id)
WHERE state IN ('queued', 'planning', 'running');

CREATE TABLE public.run_steps (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    step_key text NOT NULL,
    position int NOT NULL,
    spec jsonb NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'succeeded', 'failed')),
    attempt_count int NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    PRIMARY KEY (project_id, run_id, step_key),
    UNIQUE (project_id, run_id, position),
    FOREIGN KEY (project_id, run_id) REFERENCES public.runs(project_id, id)
);

CREATE TABLE public.run_step_dependencies (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    step_key text NOT NULL,
    prerequisite text NOT NULL,
    PRIMARY KEY (project_id, run_id, step_key, prerequisite),
    FOREIGN KEY (project_id, run_id, step_key) REFERENCES public.run_steps(project_id, run_id, step_key),
    FOREIGN KEY (project_id, run_id, prerequisite) REFERENCES public.run_steps(project_id, run_id, step_key),
    CHECK (step_key <> prerequisite)
);

CREATE TABLE public.run_attempts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    step_key text NOT NULL,
    generation bigint NOT NULL,
    number int NOT NULL CHECK (number > 0),
    state text NOT NULL CHECK (state IN ('running', 'succeeded', 'failed', 'expired', 'interrupted', 'unknown')),
    effect text NOT NULL DEFAULT 'file' CHECK (effect IN ('file', 'external')),
    lease_until timestamptz NOT NULL,
    receipt jsonb,
    UNIQUE (project_id, run_id, step_key, number),
    UNIQUE (project_id, run_id, id),
    FOREIGN KEY (project_id, run_id, step_key) REFERENCES public.run_steps(project_id, run_id, step_key)
);
CREATE UNIQUE INDEX one_live_attempt_per_step ON public.run_attempts(project_id, run_id, step_key) WHERE state = 'running';

CREATE TABLE public.run_artifacts (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    name text NOT NULL,
    attempt_id bigint NOT NULL,
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    PRIMARY KEY (project_id, run_id, name),
    FOREIGN KEY (project_id, run_id, attempt_id) REFERENCES public.run_attempts(project_id, run_id, id)
);
