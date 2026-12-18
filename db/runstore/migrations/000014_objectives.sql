CREATE TABLE public.project_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    kind text NOT NULL CHECK(kind IN ('file','git','database','metric','webhook','upstream','user','experiment')),
    source text NOT NULL,
    event_key text NOT NULL,
    version text NOT NULL,
    lineage bigint[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,id),
    UNIQUE(project_id,kind,source,event_key)
);
CREATE INDEX project_event_source ON public.project_events(project_id,kind,source,id);

CREATE TABLE public.objectives (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    task_id bigint NOT NULL,
    task_revision integer NOT NULL,
    name text NOT NULL,
    revision integer NOT NULL DEFAULT 1,
    state text NOT NULL DEFAULT 'active' CHECK(state IN ('active','paused','closed','blocked')),
    kind text NOT NULL CHECK(kind IN ('schedule','event')),
    event_kind text NOT NULL DEFAULT '',
    event_source text NOT NULL DEFAULT '',
    schedule jsonb,
    next_due timestamptz,
    check_after timestamptz NOT NULL DEFAULT clock_timestamp(),
    reason text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,id),
    FOREIGN KEY(project_id,task_id,task_revision) REFERENCES public.task_revisions(project_id,task_id,revision)
);

CREATE TABLE public.objective_fires (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    objective_id bigint NOT NULL,
    fire_key text NOT NULL,
    slot timestamptz,
    event_id bigint,
    run_id bigint,
    state text NOT NULL CHECK(state IN ('pending','skipped','queued','merged')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,objective_id,fire_key),
    FOREIGN KEY(project_id,objective_id) REFERENCES public.objectives(project_id,id),
    FOREIGN KEY(project_id,event_id) REFERENCES public.project_events(project_id,id),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id)
);
CREATE INDEX objective_fire_history ON public.objective_fires(project_id,objective_id,id DESC);
CREATE INDEX objective_events_seen ON public.objective_fires(project_id,objective_id,event_id) WHERE event_id IS NOT NULL;

CREATE TABLE public.objective_runs (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    objective_id bigint NOT NULL,
    lineage bigint[] NOT NULL,
    PRIMARY KEY(project_id,run_id),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id),
    FOREIGN KEY(project_id,objective_id) REFERENCES public.objectives(project_id,id)
);
