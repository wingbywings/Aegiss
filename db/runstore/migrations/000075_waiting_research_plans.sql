-- A latest-baseline plan has no scheduled instant until the operator confirms a version.
ALTER TABLE public.research_plans ALTER COLUMN next_slot DROP NOT NULL;
