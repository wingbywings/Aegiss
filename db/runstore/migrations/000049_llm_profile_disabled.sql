-- Keep disabled connections in their saved position, including imported ones.
ALTER TABLE public.llm_profiles ADD COLUMN disabled boolean NOT NULL DEFAULT false;
