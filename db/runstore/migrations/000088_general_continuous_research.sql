-- Replace legacy competitor_tracking_v1 with universal template-free continuous research (general_v1).
-- Remove all existing continuous research series and explorations created by continuous research periods.

ALTER TABLE public.research_series ALTER COLUMN template SET DEFAULT 'general_v1';

DO $$
DECLARE
    c record;
    exp_ids bigint[];
BEGIN
    -- Raise size limits from 256 KiB (262144) to 1 MiB (1048576) on research_versions and research_periods.
    FOR c IN
        SELECT conname, conrelid::regclass AS tbl
        FROM pg_constraint
        WHERE conrelid IN ('public.research_versions'::regclass, 'public.research_periods'::regclass)
          AND contype = 'c'
          AND pg_get_constraintdef(oid) LIKE '%262144%'
    LOOP
        EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I', c.tbl, c.conname);
    END LOOP;

    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'public.research_versions'::regclass AND conname = 'research_versions_data_size_check'
    ) THEN
        ALTER TABLE public.research_versions ADD CONSTRAINT research_versions_data_size_check CHECK (octet_length(data::text) <= 1048576);
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'public.research_versions'::regclass AND conname = 'research_versions_report_size_check'
    ) THEN
        ALTER TABLE public.research_versions ADD CONSTRAINT research_versions_report_size_check CHECK (octet_length(report) <= 1048576);
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'public.research_periods'::regclass AND conname = 'research_periods_frozen_size_check'
    ) THEN
        ALTER TABLE public.research_periods ADD CONSTRAINT research_periods_frozen_size_check CHECK (octet_length(frozen_input::text) <= 1048576);
    END IF;

    -- Collect explorations linked exclusively to continuous research periods/versions.
    SELECT coalesce(array_agg(DISTINCT id), '{}'::bigint[]) INTO exp_ids
    FROM (
        SELECT exploration_id AS id FROM public.research_periods WHERE exploration_id IS NOT NULL
        UNION
        SELECT exploration_id AS id FROM public.research_versions WHERE exploration_id IS NOT NULL
    ) s;

    -- Remove continuous research records first.
    UPDATE public.research_series SET baseline_version_id = NULL;
    DELETE FROM public.research_inbox;
    DELETE FROM public.research_call_charges;
    DELETE FROM public.research_fires;
    DELETE FROM public.research_plans;
    DELETE FROM public.research_baseline_events;

    IF to_regclass('public.knowledge_feedback') IS NOT NULL THEN
        DELETE FROM public.knowledge_feedback
        WHERE series_id IS NOT NULL
           OR period_id IS NOT NULL
           OR (array_length(exp_ids, 1) IS NOT NULL AND exploration_id = ANY(exp_ids));
    END IF;

    UPDATE public.research_periods SET source_version_id = NULL, previous_baseline_version_id = NULL;
    DELETE FROM public.research_versions;
    DELETE FROM public.research_periods;
    DELETE FROM public.research_series;

    -- Clean up explorations belonging to those deleted continuous research periods.
    IF array_length(exp_ids, 1) IS NOT NULL THEN
        IF to_regclass('public.method_sources') IS NOT NULL THEN
            DELETE FROM public.method_sources WHERE exploration_id = ANY(exp_ids);
        END IF;
        IF to_regclass('public.knowledge_uses') IS NOT NULL THEN
            DELETE FROM public.knowledge_uses WHERE exploration_id = ANY(exp_ids);
        END IF;
        IF to_regclass('public.knowledge_versions') IS NOT NULL THEN
            UPDATE public.knowledge_versions k
            SET source_task = NULL,
                source_node = NULL,
                state = CASE
                    WHEN state = 'verified' AND source_node IS NOT NULL AND NOT EXISTS (
                        SELECT 1 FROM public.exploration_nodes n
                        WHERE n.id = k.source_node AND n.kind = 'fact' AND n.state = 'confirmed'
                          AND NOT (n.exploration_id = ANY(exp_ids))
                    ) THEN 'withdrawn'
                    ELSE state
                END
            WHERE source_task = ANY(exp_ids);
        END IF;
        IF to_regclass('public.domain_artifacts') IS NOT NULL THEN
            UPDATE public.domain_artifacts SET source_task = NULL WHERE source_task = ANY(exp_ids);
        END IF;
        IF to_regclass('public.domain_mcp_calls') IS NOT NULL THEN
            DELETE FROM public.domain_mcp_calls WHERE exploration_id = ANY(exp_ids);
        END IF;
        IF to_regclass('public.approval_judge_attempts') IS NOT NULL THEN
            DELETE FROM public.approval_judge_attempts WHERE exploration_id = ANY(exp_ids);
        END IF;
        IF to_regclass('public.llm_records') IS NOT NULL THEN
            DELETE FROM public.llm_records
            WHERE split_part(session_id, '-', 1) IN (
                SELECT 'exp' || id::text FROM unnest(exp_ids) AS id
            );
        END IF;
        DELETE FROM public.explorations WHERE id = ANY(exp_ids);
    END IF;
END $$;
