-- is_material describes the publishing workspace, not the intended use.
CREATE OR REPLACE FUNCTION public.artifact_default_kind(source_path text) RETURNS text
 LANGUAGE sql IMMUTABLE STRICT AS $$
 SELECT CASE WHEN source_path ~* '[.](md|markdown|mdx|txt|pdf|docx?|rtf|odt|pptx?|odp|html?|rst|epub)$'
   OR source_path ~* '(^|/)(readme|license|changelog|report)$'
   THEN 'material' ELSE 'file' END
$$;
ALTER TABLE public.domain_artifacts ADD COLUMN IF NOT EXISTS kind text
 CHECK (kind IN ('material','file'));
UPDATE public.domain_artifacts SET kind=public.artifact_default_kind(source_path) WHERE kind IS NULL;
ALTER TABLE public.domain_artifacts ALTER COLUMN kind SET NOT NULL;
-- Retain the original receipt. Agent reads must not reactivate an unpinned version.
ALTER TABLE public.domain_references ADD COLUMN IF NOT EXISTS unpinned_at timestamptz;
