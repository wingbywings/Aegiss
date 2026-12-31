-- Support in-place continuous/repeated runs by advancing exploration.revision
-- on the root task instead of allocating a new exploration and copying its workspace.
ALTER TABLE public.research_fires
    DROP CONSTRAINT IF EXISTS research_fires_exploration_id_key;

ALTER TABLE public.research_fires
    ADD COLUMN IF NOT EXISTS exploration_revision bigint,
    ADD COLUMN IF NOT EXISTS in_place boolean NOT NULL DEFAULT false;

-- Child-task fires (clean mode / legacy rows) still own a unique exploration_id.
CREATE UNIQUE INDEX IF NOT EXISTS research_fires_unique_child_exp
    ON public.research_fires(exploration_id)
    WHERE exploration_id IS NOT NULL AND NOT in_place;

-- In-place fires are unique per (exploration_id, exploration_revision).
CREATE UNIQUE INDEX IF NOT EXISTS research_fires_unique_inplace_rev
    ON public.research_fires(exploration_id, exploration_revision)
    WHERE exploration_id IS NOT NULL AND in_place AND exploration_revision IS NOT NULL;

CREATE INDEX IF NOT EXISTS research_fires_exp_rev
    ON public.research_fires(exploration_id, exploration_revision DESC)
    WHERE exploration_id IS NOT NULL;

-- Preserve completed in-place run metadata when archiving a revision to start the next one.
ALTER TABLE public.exploration_revisions
    ADD COLUMN IF NOT EXISTS run_archived boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS run_fire_id bigint,
    ADD COLUMN IF NOT EXISTS status text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS summary text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS handoff jsonb,
    ADD COLUMN IF NOT EXISTS trigger_reason text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS started_at timestamptz,
    ADD COLUMN IF NOT EXISTS finished_at timestamptz;

-- Route approval inbox notices only to the active fire for the current revision.
CREATE OR REPLACE FUNCTION public.research_approval_notice() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status='pending' THEN
  INSERT INTO public.research_inbox(project_id,fire_id,category,event_key,detail)
  SELECT f.project_id,f.id,'approval','tool:'||NEW.id,'tool_approval'
  FROM public.research_fires f
  JOIN public.explorations e ON e.id=f.exploration_id
  WHERE f.exploration_id=NEW.exploration_id
    AND (NOT f.in_place OR f.exploration_revision=e.revision)
  ON CONFLICT DO NOTHING;
 ELSE
  UPDATE public.research_inbox i SET read_at=coalesce(i.read_at,now())
  FROM public.research_fires f
  JOIN public.explorations e ON e.id=f.exploration_id
  WHERE f.exploration_id=NEW.exploration_id
    AND (NOT f.in_place OR f.exploration_revision=e.revision)
    AND i.fire_id=f.id AND i.event_key='tool:'||NEW.id;
 END IF;
 RETURN NEW;
END $$;
