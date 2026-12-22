-- Existing recall history has no revision/attempt attestation. Preserve it
-- without retroactively labelling it as grounded usage.
ALTER TABLE public.knowledge_uses
 ADD COLUMN IF NOT EXISTS revision bigint,
 ADD COLUMN IF NOT EXISTS attempt_id bigint;
CREATE INDEX IF NOT EXISTS knowledge_uses_revision ON public.knowledge_uses
 (project_id,exploration_id,revision,version_id,role,attempt_id);

ALTER TABLE public.knowledge_feedback
 ADD COLUMN IF NOT EXISTS recall_use_id bigint REFERENCES public.knowledge_uses(id) ON DELETE SET NULL,
 ADD COLUMN IF NOT EXISTS attempt_id bigint;
CREATE INDEX IF NOT EXISTS knowledge_feedback_recall ON public.knowledge_feedback(recall_use_id);

CREATE OR REPLACE FUNCTION public.knowledge_uses_feedback() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO public.knowledge_feedback(project_id,version_id,kind,exploration_id,revision,attempt_id,series_id,period_id,operator,reason,recall_use_id)
    SELECT NEW.project_id,NEW.version_id,'recalled',NEW.exploration_id,NEW.revision,NEW.attempt_id,p.series_id,p.id,NEW.role,coalesce(NEW.channel,'recall'),NEW.id
    FROM (SELECT 1) x LEFT JOIN public.research_periods p ON p.project_id=NEW.project_id AND p.exploration_id=NEW.exploration_id;
    RETURN NEW;
END
$$;

-- Corrections are proposals, not revisions of an already accepted claim.
-- Allow a new proposal after a rejection. Keep the original as evidence.
ALTER TABLE public.knowledge_versions ADD COLUMN IF NOT EXISTS correction_of bigint;
UPDATE public.knowledge_versions k SET correction_of=k.prior,prior=NULL
WHERE k.correction_of IS NULL AND k.state IN ('pending','rejected') AND k.prior IS NOT NULL
 AND EXISTS(SELECT FROM public.knowledge_feedback f WHERE f.project_id=k.project_id
            AND f.candidate_id=k.id AND f.version_id=k.prior AND f.kind IN ('correction','conflict'))
 AND NOT EXISTS(SELECT FROM public.knowledge_versions child WHERE child.prior=k.id);
CREATE UNIQUE INDEX IF NOT EXISTS knowledge_pending_correction ON public.knowledge_versions(project_id,correction_of)
 WHERE state='pending' AND correction_of IS NOT NULL;
