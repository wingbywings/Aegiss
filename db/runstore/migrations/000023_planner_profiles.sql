CREATE TABLE public.planner_profiles (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    definition jsonb NOT NULL,
    digest text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,id)
);

CREATE TABLE public.planner_profile_checks (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    profile_id bigint NOT NULL,
    baseline_id bigint,
    baseline_epoch int NOT NULL,
    binding text NOT NULL,
    state text NOT NULL DEFAULT 'evaluating' CHECK(state IN ('evaluating','qualified','rejected','inconclusive')),
    lease_until timestamptz NOT NULL,
    report jsonb,
    digest text,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,id),
    FOREIGN KEY(project_id,profile_id) REFERENCES public.planner_profiles(project_id,id),
    FOREIGN KEY(project_id,baseline_id) REFERENCES public.planner_profiles(project_id,id)
);
CREATE UNIQUE INDEX planner_check_project_inflight ON public.planner_profile_checks(project_id) WHERE state='evaluating';
CREATE INDEX planner_checks_project_age ON public.planner_profile_checks(project_id,created_at);

CREATE TABLE public.planner_profile_switches (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    epoch int NOT NULL CHECK (epoch > 1),
    active_id bigint,
    previous_id bigint,
    active_binding text,
    previous_binding text,
    check_id bigint,
    rollout int NOT NULL CHECK (rollout BETWEEN 1 AND 100),
    decision text NOT NULL CHECK (decision IN ('activate','rollback')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,epoch),
    FOREIGN KEY(project_id,active_id) REFERENCES public.planner_profiles(project_id,id),
    FOREIGN KEY(project_id,previous_id) REFERENCES public.planner_profiles(project_id,id),
    FOREIGN KEY(project_id,check_id) REFERENCES public.planner_profile_checks(project_id,id),
    CHECK((active_id IS NULL) = (active_binding IS NULL)),
    CHECK((previous_id IS NULL) = (previous_binding IS NULL))
);

CREATE TABLE public.run_planner_profiles (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    profile_id bigint,
    binding text,
    epoch int NOT NULL,
    PRIMARY KEY(project_id,run_id),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id),
    FOREIGN KEY(project_id,profile_id) REFERENCES public.planner_profiles(project_id,id),
    CHECK((profile_id IS NULL) = (binding IS NULL))
);
