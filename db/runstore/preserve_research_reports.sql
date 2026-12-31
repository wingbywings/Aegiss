-- Preserve valid historical continuous-research report bodies in domain_artifacts
-- and rewrite their report_index activities before dropping research_versions.
-- Withdrawn or unvalidated versions are intentionally not migrated so their
-- report_index keeps research_version_id and RelatedReport continues rejecting them.
DO $$
DECLARE
    v record;
    content_bytes bytea;
    content_digest text;
    candidate_name text;
    migrated_id bigint;
    migrated_path text;
    artifact_name text;
    next_ver integer;
    updated_count integer;
    latest_valid_id bigint;
BEGIN
    IF to_regclass('public.research_versions') IS NULL THEN
        RETURN;
    END IF;
    FOR v IN
        SELECT rv.id, rv.project_id, rv.period_id, rv.exploration_id, rv.revision,
               rv.report, rv.created_at
        FROM public.research_versions rv
        JOIN public.explorations e
          ON e.project_id = rv.project_id AND e.id = rv.exploration_id
        WHERE rv.exploration_id IS NOT NULL
          AND rv.withdrawn_at IS NULL
          AND rv.status IN ('validated', 'accepted', 'confirmed')
          AND octet_length(rv.report) > 0
          AND octet_length(rv.report) <= 33554432
        ORDER BY rv.id ASC
    LOOP
        content_bytes := convert_to(v.report, 'UTF8');
        content_digest := encode(sha256(content_bytes), 'hex');

        candidate_name := NULL;
        BEGIN
            SELECT a.detail::jsonb->>'name' INTO candidate_name
            FROM public.task_activities a
            WHERE a.exploration_id = v.exploration_id
              AND a.kind = 'report_index'
              AND a.worker = 'system'
              AND a.detail LIKE '{%'
              AND (a.detail::jsonb->>'research_version_id') = v.id::text
            ORDER BY a.id DESC
            LIMIT 1;
        EXCEPTION WHEN invalid_text_representation OR data_exception THEN
            candidate_name := NULL;
        END;

        IF candidate_name IS NULL
           OR length(candidate_name) > 255
           OR left(candidate_name, 1) = '.'
           OR candidate_name ~ '[/\\]'
           OR candidate_name ~ E'[\r\n]'
           OR candidate_name !~* '[.](md|txt)$' THEN
            candidate_name := 'research-v' || v.id::text || '.md';
        END IF;

        migrated_id := NULL;
        migrated_path := NULL;
        SELECT da.id, da.source_path INTO migrated_id, migrated_path
        FROM public.domain_artifacts da
        WHERE da.project_id = v.project_id
          AND da.source_task = v.exploration_id
          AND da.digest = content_digest
          AND da.withdrawn_at IS NULL
          AND NOT da.is_material
          AND da.kind = 'material'
        ORDER BY da.id DESC
        LIMIT 1;

        IF migrated_id IS NULL THEN
            migrated_path := candidate_name;
            artifact_name := 'research-report-' || v.exploration_id::text || '-v' || v.id::text || '.md';
            SELECT COALESCE(max(da.version), 0) + 1 INTO next_ver
            FROM public.domain_artifacts da
            WHERE da.project_id = v.project_id AND da.name = artifact_name;

            INSERT INTO public.domain_artifacts(
                project_id, source_task, source_path, name, summary, version,
                content, digest, body, is_material, kind, created_at
            )
            VALUES (
                v.project_id, v.exploration_id, migrated_path, artifact_name,
                'Migrated continuous research report', next_ver,
                content_bytes, content_digest, v.report, false, 'material', v.created_at
            )
            RETURNING id INTO migrated_id;
        END IF;

        updated_count := 0;
        BEGIN
            UPDATE public.task_activities a
            SET detail = (
                    (a.detail::jsonb - 'research_version_id')
                    || jsonb_build_object(
                        'artifact_id', migrated_id,
                        'name', migrated_path,
                        'sha256', content_digest,
                        'source_task', v.exploration_id,
                        'revision', v.revision
                    )
                )::text,
                summary = 'Task #' || v.exploration_id::text || ' ' || migrated_path || ' sha256=' || content_digest
            WHERE a.exploration_id = v.exploration_id
              AND a.kind = 'report_index'
              AND a.worker = 'system'
              AND a.detail LIKE '{%'
              AND (a.detail::jsonb->>'research_version_id') = v.id::text;
            GET DIAGNOSTICS updated_count = ROW_COUNT;
        EXCEPTION WHEN invalid_text_representation OR data_exception THEN
            updated_count := 0;
        END;

        IF updated_count = 0 THEN
            SELECT rv2.id INTO latest_valid_id
            FROM public.research_versions rv2
            WHERE rv2.project_id = v.project_id
              AND rv2.exploration_id = v.exploration_id
              AND rv2.withdrawn_at IS NULL
              AND rv2.status IN ('validated', 'accepted', 'confirmed')
              AND octet_length(rv2.report) > 0
            ORDER BY rv2.id DESC
            LIMIT 1;

            IF latest_valid_id = v.id AND NOT EXISTS (
                SELECT 1 FROM public.task_activities a
                WHERE a.exploration_id = v.exploration_id
                  AND a.kind = 'report_index'
                  AND a.worker = 'system'
            ) THEN
                INSERT INTO public.task_activities(
                    exploration_id, intent_id, worker, kind, summary, detail, attempt_id
                )
                VALUES (
                    v.exploration_id, NULL, 'system', 'report_index',
                    'Task #' || v.exploration_id::text || ' ' || migrated_path || ' sha256=' || content_digest,
                    jsonb_build_object(
                        'source_task', v.exploration_id,
                        'revision', v.revision,
                        'artifact_id', migrated_id,
                        'name', migrated_path,
                        'sha256', content_digest
                    )::text,
                    0
                );
            END IF;
        END IF;
    END LOOP;
END $$;
