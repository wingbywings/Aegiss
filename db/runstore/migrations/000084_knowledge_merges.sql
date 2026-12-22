-- Keep duplicate candidates and their original evidence in review history.
-- A merge is an explicit review decision, not an additional live version.
ALTER TABLE public.knowledge_versions ADD COLUMN IF NOT EXISTS merged_into bigint;
CREATE INDEX IF NOT EXISTS knowledge_merged_candidates ON public.knowledge_versions(project_id,merged_into)
 WHERE merged_into IS NOT NULL;
