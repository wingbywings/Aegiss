-- Keep only the IDs needed to clean files after the workspace is bound.
-- The migration runner deletes the corresponding project rows in this
-- transaction, including restrictive FKs and scoped services.
CREATE TABLE IF NOT EXISTS public.retired_project_files (
    project_id bigint PRIMARY KEY,
    explorations bigint[] NOT NULL,
    conversations bigint[] NOT NULL
);
DO $$
BEGIN
    IF EXISTS (SELECT FROM information_schema.columns
               WHERE table_schema='public' AND table_name='projects' AND column_name='kind') THEN
        INSERT INTO public.retired_project_files
        SELECT p.id, ARRAY(SELECT id FROM public.explorations WHERE project_id=p.id),
                     ARRAY(SELECT id FROM public.conversations WHERE project_id=p.id)
        FROM public.projects p WHERE p.kind='temporary';
    END IF;
END $$;

DROP TABLE IF EXISTS public.task_transfer_notes;
DELETE FROM public.request_keys WHERE action='transfer-temporary-task';

-- Existing domains retain access. New domains require explicit opt-in.
ALTER TABLE public.projects DROP COLUMN IF EXISTS kind,
    ADD COLUMN IF NOT EXISTS mcp_visible boolean NOT NULL DEFAULT true;
ALTER TABLE public.projects ALTER COLUMN mcp_visible SET DEFAULT false;
