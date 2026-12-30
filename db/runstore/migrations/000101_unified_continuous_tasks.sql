-- Unify continuous research and standard tasks into a single task model.
-- Preserve surviving research_series explorations as workbench tasks/triggers,
-- add structured continuity handoff and continuous follow-up trigger mode,
-- and retire research_series/periods/versions/baseline/plans and research_planner.

ALTER TABLE public.explorations
    ADD COLUMN IF NOT EXISTS handoff jsonb;

ALTER TABLE public.explorations
    DROP CONSTRAINT IF EXISTS explorations_handoff_check,
    ADD CONSTRAINT explorations_handoff_check
        CHECK (handoff IS NULL OR (jsonb_typeof(handoff) = 'object' AND octet_length(handoff::text) <= 65536));

DO $$
DECLARE
    c record;
BEGIN
    FOR c IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'public.workbench_triggers'::regclass
          AND contype = 'c'
    LOOP
        EXECUTE format('ALTER TABLE public.workbench_triggers DROP CONSTRAINT %I', c.conname);
    END LOOP;
END $$;

ALTER TABLE public.workbench_triggers
    ADD CONSTRAINT workbench_triggers_kind_check
        CHECK (kind IN ('manual','schedule','event','continuous')),
    ADD CONSTRAINT workbench_triggers_config_kind_check
        CHECK (jsonb_typeof(config) = 'object' AND config->>'kind' = kind),
    ADD CONSTRAINT workbench_triggers_slot_check
        CHECK (
            (kind = 'schedule' AND enabled = (next_slot IS NOT NULL))
            OR (kind = 'continuous' AND (enabled OR next_slot IS NULL))
            OR (kind IN ('manual', 'event') AND next_slot IS NULL)
        );

-- Archive surviving research_series explorations into unified task history.
DO $$
DECLARE
    s record;
    p record;
    root_exp_id bigint;
    manual_trigger_id bigint;
BEGIN
    IF to_regclass('public.research_series') IS NOT NULL
       AND to_regclass('public.research_periods') IS NOT NULL THEN
        FOR s IN SELECT id, project_id, turbo_mode FROM public.research_series ORDER BY id LOOP
            root_exp_id := NULL;
            manual_trigger_id := NULL;
            FOR p IN
                SELECT id, exploration_id, period_no
                FROM public.research_periods
                WHERE project_id = s.project_id
                  AND series_id = s.id
                  AND exploration_id IS NOT NULL
                ORDER BY period_no ASC, id ASC
            LOOP
                IF EXISTS (
                    SELECT 1 FROM public.research_fires f
                    WHERE f.project_id = s.project_id
                      AND f.exploration_id = p.exploration_id
                      AND f.trigger_id IS NOT NULL
                ) THEN
                    CONTINUE;
                END IF;

                IF root_exp_id IS NULL THEN
                    root_exp_id := p.exploration_id;
                    IF s.turbo_mode THEN
                        UPDATE public.explorations
                        SET turbo_mode = true
                        WHERE project_id = s.project_id
                          AND id = root_exp_id
                          AND NOT restricted_writes;
                    END IF;
                ELSE
                    IF manual_trigger_id IS NULL THEN
                        SELECT id INTO manual_trigger_id
                        FROM public.workbench_triggers
                        WHERE project_id = s.project_id
                          AND root_id = root_exp_id
                          AND kind = 'manual';

                        IF manual_trigger_id IS NULL THEN
                            INSERT INTO public.workbench_triggers(project_id, root_id, kind, enabled, next_slot, config)
                            VALUES (
                                s.project_id,
                                root_exp_id,
                                'manual',
                                true,
                                NULL,
                                jsonb_build_object(
                                    'kind', 'manual',
                                    'schedule', jsonb_build_object('timezone', 'UTC', 'misfire', 'latest', 'window_minutes', 60),
                                    'limits', jsonb_build_object('calls', 80, 'tokens', 500000, 'micros', 0, 'workers', 2, 'concurrent', 1, 'minutes', 60),
                                    'carryover', true,
                                    'workspace_mode', 'inherit'
                                )
                            )
                            RETURNING id INTO manual_trigger_id;
                        END IF;
                    END IF;

                    -- Remove any legacy plan fire pointing at this exploration before re-attaching.
                    DELETE FROM public.research_fires
                    WHERE project_id = s.project_id
                      AND exploration_id = p.exploration_id
                      AND trigger_id IS NULL;

                    INSERT INTO public.research_fires(
                        project_id, trigger_id, plan_revision, config,
                        event_key, state, reason, exploration_id
                    )
                    VALUES (
                        s.project_id,
                        manual_trigger_id,
                        1,
                        jsonb_build_object(
                            'kind', 'manual',
                            'limits', jsonb_build_object('calls', 80, 'tokens', 500000, 'micros', 0, 'workers', 2, 'concurrent', 1, 'minutes', 60),
                            'carryover', true,
                            'workspace_mode', 'inherit'
                        ),
                        'migrated:period:' || p.id::text,
                        'started',
                        'migrated',
                        p.exploration_id
                    )
                    ON CONFLICT (trigger_id, event_key) DO NOTHING;
                END IF;
            END LOOP;
        END LOOP;
    END IF;

    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = 'public' AND table_name = 'research_fires' AND column_name = 'plan_id'
    ) THEN
        DELETE FROM public.research_fires WHERE plan_id IS NOT NULL OR trigger_id IS NULL;
    ELSE
        DELETE FROM public.research_fires WHERE trigger_id IS NULL;
    END IF;
END $$;

ALTER TABLE public.research_fires DROP CONSTRAINT IF EXISTS research_fire_owner;
ALTER TABLE public.research_fires
    DROP COLUMN IF EXISTS plan_id,
    DROP COLUMN IF EXISTS period_id,
    DROP COLUMN IF EXISTS source_version_id,
    DROP COLUMN IF EXISTS baseline_at_start,
    DROP COLUMN IF EXISTS result_version_id;
ALTER TABLE public.research_fires
    ALTER COLUMN trigger_id SET NOT NULL;

-- Replace triggers/functions that referenced retired research_* tables.
DO $$
BEGIN
    IF to_regclass('public.research_versions') IS NOT NULL THEN
        DROP TRIGGER IF EXISTS research_gap_notice ON public.research_versions;
    END IF;
END $$;
DROP FUNCTION IF EXISTS public.research_gap_notice();

UPDATE public.knowledge_feedback
SET series_id = NULL, period_id = NULL
WHERE series_id IS NOT NULL OR period_id IS NOT NULL;

CREATE OR REPLACE FUNCTION public.knowledge_uses_feedback() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO public.knowledge_feedback(project_id, version_id, kind, exploration_id, revision, attempt_id, operator, reason, recall_use_id)
    VALUES (NEW.project_id, NEW.version_id, 'recalled', NEW.exploration_id, NEW.revision, NEW.attempt_id, NEW.role, coalesce(NEW.channel, 'recall'), NEW.id);
    RETURN NEW;
END
$$;

-- Invalidate verified extractions that depended exclusively on retired research_versions.
UPDATE public.knowledge_versions
SET state = 'withdrawn'
WHERE state = 'verified'
  AND extraction_sources IS NOT NULL
  AND EXISTS (
      SELECT 1 FROM jsonb_to_recordset(extraction_sources) r(kind text)
      WHERE r.kind = 'research'
  );

-- Keep exact signature so public.knowledge_live view remains intact.
CREATE OR REPLACE FUNCTION public.knowledge_sources_valid(p bigint, t bigint, refs jsonb) RETURNS boolean
LANGUAGE sql STABLE PARALLEL SAFE AS $$
 SELECT refs IS NULL OR (t IS NOT NULL AND jsonb_array_length(refs)>0 AND NOT EXISTS (
 SELECT FROM jsonb_to_recordset(refs) r(kind text,id bigint,revision bigint,digest text)
 WHERE NOT CASE WHEN r.kind='research' THEN false
 ELSE EXISTS (
   SELECT FROM public.exploration_nodes n JOIN public.explorations e ON e.id=n.exploration_id
    WHERE e.project_id=p AND e.id=t AND n.id=r.id AND n.revision=r.revision
     AND n.kind='fact' AND n.state='confirmed'
     AND (n.attempt_id=0 OR EXISTS(SELECT FROM public.exploration_attempts a WHERE a.id=n.attempt_id AND a.state='done'))
     AND (r.kind<>'report' OR (n.payload->>'delivery_sha256'=r.digest AND NOT EXISTS (
        SELECT FROM public.domain_artifacts a WHERE a.project_id=p AND a.source_task=t
          AND a.digest=r.digest AND a.withdrawn_at IS NOT NULL))))
 END))
$$;

-- Drop retired continuous research tables in dependency order.
DROP TABLE IF EXISTS public.research_plans CASCADE;
DROP TABLE IF EXISTS public.research_baseline_events CASCADE;
ALTER TABLE IF EXISTS public.research_series DROP CONSTRAINT IF EXISTS research_series_baseline_fk;
DROP TABLE IF EXISTS public.research_versions CASCADE;
DROP TABLE IF EXISTS public.research_periods CASCADE;
DROP TABLE IF EXISTS public.research_series CASCADE;

-- Merge research_planner conversations into built-in @auto and remove the role.
UPDATE public.conversations
SET agent_kind = 'auto', agent_key = 'auto'
WHERE agent_kind = 'research_planner' OR agent_key = 'research_planner';

ALTER TABLE public.conversations
    DROP CONSTRAINT IF EXISTS research_planner_domain,
    DROP CONSTRAINT IF EXISTS conversations_agent_kind_check,
    ADD CONSTRAINT conversations_agent_kind_check
        CHECK (agent_kind IN ('legacy', 'assistant', 'auto', 'custom'));

ALTER TABLE public.chat_agents
    DROP CONSTRAINT IF EXISTS chat_agents_agent_key_check,
    ADD CONSTRAINT chat_agents_agent_key_check
        CHECK (agent_key NOT IN ('auto', 'assistant'));

DELETE FROM public.skill_agent_bindings WHERE agent_key = 'research_planner';
DELETE FROM public.mcp_agent_bindings WHERE agent_key = 'research_planner';
DELETE FROM public.system_settings
WHERE key = 'global_session_tools:research_planner'
   OR key LIKE 'session_tools:%:research_planner';
DELETE FROM public.global_role_models WHERE role_key = 'research_planner';

ALTER TABLE public.global_role_models
    DROP CONSTRAINT IF EXISTS global_role_models_role_key_check,
    ADD CONSTRAINT global_role_models_role_key_check
        CHECK (role_key IN ('main','goals','planner','worker','auto','assistant','memory'));
