-- Continuous research, frozen period inputs, immutable result versions and baselines.
CREATE TABLE IF NOT EXISTS public.research_series (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    title text NOT NULL,
    template text NOT NULL DEFAULT 'competitor_tracking_v1',
    baseline_version_id bigint,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id, id)
);

CREATE TABLE IF NOT EXISTS public.research_versions (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    series_id bigint NOT NULL,
    period_id bigint NOT NULL,
    exploration_id bigint,
    revision bigint NOT NULL DEFAULT 1,
    schema_version integer NOT NULL DEFAULT 1,
    data jsonb NOT NULL,
    report text NOT NULL,
    digest text NOT NULL,
    status text NOT NULL CHECK(status IN ('draft','validated','accepted','confirmed','rejected','withdrawn','failed')),
    validation jsonb NOT NULL DEFAULT '{}'::jsonb,
    baseline_blockers jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    accepted_at timestamptz,
    withdrawn_at timestamptz,
    UNIQUE(project_id, id),
    FOREIGN KEY(project_id, series_id) REFERENCES public.research_series(project_id, id) ON DELETE CASCADE,
    CHECK(octet_length(data::text) <= 262144),
    CHECK(octet_length(report) <= 262144)
);

CREATE TABLE IF NOT EXISTS public.research_periods (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    series_id bigint NOT NULL,
    period_no integer NOT NULL CHECK(period_no > 0),
    exploration_id bigint,
    source_exploration_id bigint,
    source_revision bigint,
    source_version_id bigint,
    source_artifact_id bigint,
    previous_baseline_version_id bigint,
    frozen_input jsonb NOT NULL,
    frozen_digest text NOT NULL,
    extra_requirements text NOT NULL DEFAULT '',
    request_key text,
    request_digest text,
    status text NOT NULL DEFAULT 'created',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(series_id, period_no),
    UNIQUE(project_id, id),
    UNIQUE(exploration_id),
    FOREIGN KEY(project_id, series_id) REFERENCES public.research_series(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY(project_id, exploration_id) REFERENCES public.explorations(project_id, id) ON DELETE SET NULL,
    FOREIGN KEY(project_id, source_version_id) REFERENCES public.research_versions(project_id, id) DEFERRABLE INITIALLY DEFERRED,
    CHECK(octet_length(frozen_input::text) <= 262144)
);
CREATE UNIQUE INDEX IF NOT EXISTS research_period_request ON public.research_periods(project_id, request_key) WHERE request_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS research_periods_series ON public.research_periods(series_id, period_no);
CREATE INDEX IF NOT EXISTS research_versions_series ON public.research_versions(series_id, id DESC);
CREATE INDEX IF NOT EXISTS research_versions_period ON public.research_versions(period_id, id DESC);

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname='research_versions_period_fk') THEN
        ALTER TABLE public.research_versions
            ADD CONSTRAINT research_versions_period_fk FOREIGN KEY(project_id, period_id) REFERENCES public.research_periods(project_id, id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname='research_series_baseline_fk') THEN
        ALTER TABLE public.research_series
            ADD CONSTRAINT research_series_baseline_fk FOREIGN KEY(project_id, baseline_version_id) REFERENCES public.research_versions(project_id, id) DEFERRABLE INITIALLY DEFERRED;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS public.research_baseline_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    series_id bigint NOT NULL,
    version_id bigint NOT NULL,
    previous_version_id bigint,
    action text NOT NULL CHECK(action IN ('confirm','reject','rework')),
    operator text NOT NULL,
    reason text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(project_id, series_id) REFERENCES public.research_series(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY(project_id, version_id) REFERENCES public.research_versions(project_id, id)
);
CREATE UNIQUE INDEX IF NOT EXISTS research_baseline_confirm_once ON public.research_baseline_events(series_id, version_id) WHERE action='confirm';
CREATE INDEX IF NOT EXISTS research_baseline_history ON public.research_baseline_events(series_id, id);

CREATE TABLE IF NOT EXISTS public.knowledge_feedback (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    version_id bigint NOT NULL,
    kind text NOT NULL CHECK(kind IN ('recalled','cited','expired','conflict','correction')),
    series_id bigint,
    period_id bigint,
    exploration_id bigint,
    revision bigint,
    goal_id bigint,
    fact_id bigint,
    conclusion text NOT NULL DEFAULT '',
    reason text NOT NULL DEFAULT '',
    correction text NOT NULL DEFAULT '',
    operator text NOT NULL DEFAULT '',
    candidate_id bigint,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(project_id, version_id) REFERENCES public.knowledge_versions(project_id, id),
    CHECK(octet_length(conclusion) <= 4000),
    CHECK(octet_length(reason) <= 2000),
    CHECK(octet_length(correction) <= 4000)
);
CREATE INDEX IF NOT EXISTS knowledge_feedback_version ON public.knowledge_feedback(project_id, version_id, id DESC);
CREATE INDEX IF NOT EXISTS knowledge_feedback_task ON public.knowledge_feedback(project_id, exploration_id, id DESC);

CREATE OR REPLACE FUNCTION public.knowledge_uses_feedback() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO public.knowledge_feedback(project_id, version_id, kind, exploration_id, reason)
    VALUES (NEW.project_id, NEW.version_id, 'recalled', NEW.exploration_id, coalesce(NEW.channel, 'recall'));
    RETURN NEW;
END
$$;
DROP TRIGGER IF EXISTS knowledge_uses_feedback ON public.knowledge_uses;
CREATE TRIGGER knowledge_uses_feedback AFTER INSERT ON public.knowledge_uses
FOR EACH ROW EXECUTE FUNCTION public.knowledge_uses_feedback();
