-- This is a ceiling on existing grants. NULL preserves role inheritance.
ALTER TABLE public.projects
  ADD COLUMN skill_allowlist text[],
  ADD COLUMN skill_policy_revision integer NOT NULL DEFAULT 1;
ALTER TABLE public.explorations ADD COLUMN restricted_writes boolean NOT NULL DEFAULT false;
