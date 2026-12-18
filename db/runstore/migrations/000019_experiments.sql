CREATE TABLE public.experiment_datasets (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    kind text NOT NULL CHECK(kind IN ('development','holdout')),
    digest text NOT NULL,
    content bytea NOT NULL CHECK(octet_length(content) BETWEEN 1 AND 2097152),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,id),
    UNIQUE(project_id,digest)
);
CREATE INDEX experiment_dataset_project_order ON public.experiment_datasets(project_id,id);

CREATE TABLE public.experiments (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    development_id bigint NOT NULL,
    holdout_id bigint NOT NULL,
    title text NOT NULL,
    template text NOT NULL,
    hypothesis text NOT NULL,
    protocol jsonb NOT NULL,
    verifier text NOT NULL,
    revision int NOT NULL DEFAULT 1,
    baseline_revision int NOT NULL DEFAULT 1,
    stopped boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,id),
    UNIQUE(project_id,holdout_id),
    FOREIGN KEY(project_id,development_id) REFERENCES public.experiment_datasets(project_id,id),
    FOREIGN KEY(project_id,holdout_id) REFERENCES public.experiment_datasets(project_id,id),
    CHECK(development_id <> holdout_id)
);
CREATE INDEX experiments_project_order ON public.experiments(project_id,id);

CREATE TABLE public.experiment_baselines (
    project_id bigint NOT NULL,
    experiment_id bigint NOT NULL,
    revision int NOT NULL,
    strategy jsonb NOT NULL,
    source_trial bigint,
    restored_from int,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(project_id,experiment_id,revision),
    FOREIGN KEY(project_id,experiment_id) REFERENCES public.experiments(project_id,id),
    FOREIGN KEY(project_id,experiment_id,restored_from) REFERENCES public.experiment_baselines(project_id,experiment_id,revision)
);

CREATE TABLE public.experiment_trials (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    experiment_id bigint NOT NULL,
    baseline_revision int NOT NULL,
    hypothesis text NOT NULL,
    candidate jsonb NOT NULL,
    replay_of bigint,
    state text NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','evaluating','completed','failed','stopped')),
    lease_until timestamptz,
    attempts int NOT NULL DEFAULT 0,
    verdict jsonb,
    verdict_digest text,
    reproduced boolean,
    reason text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    completed_at timestamptz,
    UNIQUE(project_id,experiment_id,id),
    FOREIGN KEY(project_id,experiment_id,baseline_revision) REFERENCES public.experiment_baselines(project_id,experiment_id,revision),
    FOREIGN KEY(project_id,experiment_id,replay_of) REFERENCES public.experiment_trials(project_id,experiment_id,id),
    CHECK((state='evaluating')=(lease_until IS NOT NULL))
);
ALTER TABLE public.experiment_baselines ADD FOREIGN KEY(project_id,experiment_id,source_trial)
    REFERENCES public.experiment_trials(project_id,experiment_id,id);
CREATE INDEX experiment_queue ON public.experiment_trials(id) WHERE state IN ('queued','evaluating');
CREATE INDEX experiment_trial_project_usage ON public.experiment_trials(project_id,created_at);
