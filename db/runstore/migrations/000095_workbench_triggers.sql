CREATE TABLE public.workbench_triggers (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    root_id bigint NOT NULL,
    kind text NOT NULL CHECK (kind IN ('manual','schedule','event')),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision>0),
    enabled boolean NOT NULL DEFAULT false,
    next_slot timestamptz,
    config jsonb NOT NULL CHECK (jsonb_typeof(config)='object' AND config->>'kind'=kind),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,id),
    UNIQUE(project_id,root_id,kind),
    FOREIGN KEY(project_id,root_id) REFERENCES public.explorations(project_id,id) ON DELETE RESTRICT,
    CHECK ((enabled AND kind='schedule')=(next_slot IS NOT NULL))
);
CREATE INDEX workbench_triggers_due ON public.workbench_triggers(next_slot,id) WHERE enabled AND next_slot IS NOT NULL;

-- Ordinary tasks share admissions, budgets, receipts and inbox notices with
-- research plans. The immutable snapshot retains provenance after task cleanup.
ALTER TABLE public.research_fires
    ALTER COLUMN plan_id DROP NOT NULL,
    ADD COLUMN trigger_id bigint,
    ADD COLUMN source_execution_id bigint,
    ADD COLUMN frozen_input jsonb,
    ADD CONSTRAINT research_fire_owner CHECK (num_nonnulls(plan_id,trigger_id)=1),
    ADD FOREIGN KEY(project_id,trigger_id) REFERENCES public.workbench_triggers(project_id,id) ON DELETE CASCADE,
    ADD UNIQUE(trigger_id,slot),
    ADD UNIQUE(trigger_id,event_key);
CREATE INDEX workbench_trigger_fires ON public.research_fires(trigger_id,id DESC) WHERE trigger_id IS NOT NULL;
