-- Repair leftover continuous-research report indexes after the original 000101
-- migration dropped research_versions. Rewrite report_index rows that still
-- point at research_version_id when a matching published artifact is present.
DO $$
DECLARE
    a record;
    idx jsonb;
    migrated_id bigint;
    migrated_path text;
    report_name text;
    report_digest text;
    report_revision bigint;
BEGIN
    FOR a IN
        SELECT act.id, act.exploration_id, e.project_id, e.revision, act.detail
        FROM public.task_activities act
        JOIN public.explorations e ON e.id = act.exploration_id
        WHERE act.kind = 'report_index'
          AND act.worker = 'system'
          AND act.detail LIKE '{%'
        ORDER BY act.id ASC
    LOOP
        BEGIN
            idx := a.detail::jsonb;
        EXCEPTION WHEN invalid_text_representation OR data_exception THEN
            CONTINUE;
        END;
        IF idx->>'research_version_id' IS NULL THEN
            CONTINUE;
        END IF;
        report_digest := idx->>'sha256';
        IF report_digest IS NULL OR report_digest = '' THEN
            CONTINUE;
        END IF;

        migrated_id := NULL;
        migrated_path := NULL;
        SELECT da.id, da.source_path INTO migrated_id, migrated_path
        FROM public.domain_artifacts da
        WHERE da.project_id = a.project_id
          AND da.source_task = a.exploration_id
          AND da.digest = report_digest
          AND da.withdrawn_at IS NULL
          AND NOT da.is_material
          AND da.kind = 'material'
        ORDER BY da.id DESC
        LIMIT 1;
        IF migrated_id IS NULL THEN
            CONTINUE;
        END IF;

        report_name := idx->>'name';
        IF report_name IS NULL OR report_name = '' THEN
            report_name := migrated_path;
        END IF;
        report_revision := a.revision;
        BEGIN
            IF idx->>'revision' IS NOT NULL THEN
                report_revision := (idx->>'revision')::bigint;
            END IF;
        EXCEPTION WHEN invalid_text_representation OR data_exception THEN
            report_revision := a.revision;
        END;

        UPDATE public.task_activities
        SET detail = (
                (idx - 'research_version_id')
                || jsonb_build_object(
                    'artifact_id', migrated_id,
                    'name', report_name,
                    'sha256', report_digest,
                    'source_task', a.exploration_id,
                    'revision', report_revision
                )
            )::text,
            summary = 'Task #' || a.exploration_id::text || ' ' || report_name || ' sha256=' || report_digest
        WHERE id = a.id;
    END LOOP;
END $$;
