ALTER TABLE public.run_artifacts ADD COLUMN storage_run_id bigint;
ALTER TABLE public.run_artifacts ADD COLUMN storage_attempt_id bigint;
ALTER TABLE public.run_artifacts ADD CHECK ((storage_run_id IS NULL)=(storage_attempt_id IS NULL));
ALTER TABLE public.run_artifacts ADD FOREIGN KEY(project_id,storage_run_id,storage_attempt_id)
    REFERENCES public.run_attempts(project_id,run_id,id);

CREATE TABLE public.run_forks (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    parent_run_id bigint NOT NULL,
    checkpoint_id bigint NOT NULL,
    inherited_steps integer NOT NULL,
    PRIMARY KEY(project_id,run_id),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id),
    FOREIGN KEY(project_id,parent_run_id) REFERENCES public.runs(project_id,id),
    FOREIGN KEY(project_id,checkpoint_id) REFERENCES public.run_checkpoints(project_id,id),
    CHECK(run_id<>parent_run_id)
);

CREATE TABLE public.run_takeovers (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    holder bytea NOT NULL,
    reason text NOT NULL,
    expires_at timestamptz NOT NULL,
    released_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,run_id,id),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id)
);
CREATE UNIQUE INDEX one_run_takeover ON public.run_takeovers(project_id,run_id) WHERE released_at IS NULL;

CREATE TABLE public.takeover_inputs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    takeover_id bigint NOT NULL,
    input_hash bytea NOT NULL,
    body text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(project_id,run_id,takeover_id) REFERENCES public.run_takeovers(project_id,run_id,id),
    UNIQUE(project_id,run_id,takeover_id,input_hash)
);
