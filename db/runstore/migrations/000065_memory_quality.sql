-- Existing enabled triggers already requested model checks. New domains start
-- with local checks only. Snapshot the choice so queued work never gains AI.
ALTER TABLE public.knowledge_audit_settings ADD COLUMN IF NOT EXISTS ai_enabled boolean;
UPDATE public.knowledge_audit_settings SET ai_enabled=manual OR on_change OR daily_at IS NOT NULL OR weekly_at IS NOT NULL
 WHERE ai_enabled IS NULL;
ALTER TABLE public.knowledge_audit_settings ALTER COLUMN ai_enabled SET DEFAULT false, ALTER COLUMN ai_enabled SET NOT NULL;

ALTER TABLE public.knowledge_audit_runs
 ADD COLUMN IF NOT EXISTS ai_enabled boolean NOT NULL DEFAULT true,
 ADD COLUMN IF NOT EXISTS local_findings bigint;
ALTER TABLE public.knowledge_audit_runs ALTER COLUMN ai_enabled SET DEFAULT false;

-- One immutable pair carries both assessments and a single reviewer decision.
-- A local-only result must not count as a cached negative model response.
ALTER TABLE public.knowledge_audit_pairs
 ADD COLUMN IF NOT EXISTS local_kind text CHECK (local_kind IN ('conflict','duplicate','ambiguous','wording')),
 ADD COLUMN IF NOT EXISTS ai_checked boolean NOT NULL DEFAULT true;
CREATE INDEX IF NOT EXISTS knowledge_local_review ON public.knowledge_audit_pairs(project_id,hi DESC,lo DESC)
 WHERE local_kind IS NOT NULL AND dismissed_at IS NULL;
