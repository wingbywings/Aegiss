CREATE TABLE public.evolution_candidates (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    source_run bigint NOT NULL,
    source_generation bigint NOT NULL,
    source_state text NOT NULL,
    source_evidence text NOT NULL,
    parent_id bigint,
    kind text NOT NULL CHECK(kind IN ('fact','role','skill','tool')),
    stable_key text NOT NULL,
    definition jsonb NOT NULL,
    digest text NOT NULL,
    state text NOT NULL CHECK(state IN ('proposed','quarantined','qualified','rejected','revoked')),
    quarantine_reason text NOT NULL DEFAULT '',
    revision int NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,id),
    UNIQUE(project_id,source_run,digest),
    FOREIGN KEY(project_id,source_run) REFERENCES public.runs(project_id,id),
    FOREIGN KEY(project_id,parent_id) REFERENCES public.evolution_candidates(project_id,id),
    CHECK(parent_id IS NULL OR parent_id < id),
    CHECK((state='quarantined')=(quarantine_reason<>''))
);
CREATE INDEX evolution_project_order ON public.evolution_candidates(project_id,id);
CREATE INDEX evolution_parent ON public.evolution_candidates(project_id,parent_id);

CREATE TABLE public.evolution_checks (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    candidate_id bigint NOT NULL,
    based_on int NOT NULL,
    verifier text NOT NULL,
    state text NOT NULL DEFAULT 'evaluating' CHECK(state IN ('evaluating','completed','unavailable')),
    lease_until timestamptz NOT NULL,
    comparison jsonb,
    digest text,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(project_id,candidate_id) REFERENCES public.evolution_candidates(project_id,id)
);
CREATE INDEX evolution_check_candidates ON public.evolution_checks(project_id,candidate_id,id);
CREATE UNIQUE INDEX evolution_one_pending_check ON public.evolution_checks(project_id,candidate_id) WHERE state='evaluating';

CREATE TABLE public.evolution_publications (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_project bigint NOT NULL,
    source_candidate bigint NOT NULL,
    candidate_digest text NOT NULL,
    qualification_digest text NOT NULL,
    kind text NOT NULL CHECK(kind IN ('skill','tool')),
    workflow jsonb NOT NULL,
    revoked boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(source_project,source_candidate) REFERENCES public.evolution_candidates(project_id,id),
    UNIQUE(source_project,source_candidate)
);

CREATE TABLE public.evolution_bindings (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    stable_key text NOT NULL,
    kind text NOT NULL CHECK(kind IN ('skill','tool')),
    local_candidate bigint,
    publication_id bigint REFERENCES public.evolution_publications(id),
    workflow jsonb NOT NULL,
    revoked boolean NOT NULL DEFAULT false,
    revision int NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,id),
    FOREIGN KEY(project_id,local_candidate) REFERENCES public.evolution_candidates(project_id,id),
    CHECK((local_candidate IS NULL)<>(publication_id IS NULL))
);
CREATE UNIQUE INDEX evolution_current_binding ON public.evolution_bindings(project_id,kind,stable_key) WHERE NOT revoked;

CREATE TABLE public.evolution_binding_runs (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    binding_id bigint NOT NULL,
    binding_revision int NOT NULL,
    PRIMARY KEY(project_id,run_id),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id),
    FOREIGN KEY(project_id,binding_id) REFERENCES public.evolution_bindings(project_id,id)
);

CREATE TABLE public.evolution_task_bindings (
    project_id bigint NOT NULL,
    task_id bigint NOT NULL,
    binding_id bigint NOT NULL,
    binding_revision int NOT NULL,
    PRIMARY KEY(project_id,task_id),
    FOREIGN KEY(project_id,task_id) REFERENCES public.tasks(project_id,id),
    FOREIGN KEY(project_id,binding_id) REFERENCES public.evolution_bindings(project_id,id)
);

CREATE TABLE public.evolution_settings (
    project_id bigint PRIMARY KEY REFERENCES public.projects(id),
    enabled boolean NOT NULL
);
CREATE TABLE public.evolution_observed_events (
    event_id bigint PRIMARY KEY REFERENCES public.run_events(id),
    project_id bigint NOT NULL REFERENCES public.projects(id)
);
CREATE INDEX evolution_terminal_events ON public.run_events(project_id,id) WHERE kind IN ('run.completed','run.failed','run.cancelled');
