-- Keep workspace copies separate from domain pins and formal dependencies.
ALTER TABLE public.explorations ADD COLUMN IF NOT EXISTS artifact_imports jsonb NOT NULL DEFAULT '{}'::jsonb
 CHECK (jsonb_typeof(artifact_imports)='object');
UPDATE public.explorations e SET artifact_imports=(
 SELECT jsonb_object_agg(d->>'artifact_id',d->>'workspace_path')
 FROM jsonb_array_elements(e.dependencies) d WHERE d ? 'workspace_path'
) WHERE artifact_imports='{}' AND EXISTS (
 SELECT FROM jsonb_array_elements(e.dependencies) d WHERE d ? 'workspace_path'
);
-- Old versions use their period's frozen manifest. New submissions capture
-- the dependencies at the exact task revision that produced the version.
ALTER TABLE public.research_versions ADD COLUMN IF NOT EXISTS input_dependencies jsonb
 CHECK (jsonb_typeof(input_dependencies)='array' AND jsonb_array_length(input_dependencies)<=16);
