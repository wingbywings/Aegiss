-- Memory and research drafting roles can keep thinking off, or turn it on.
ALTER TABLE public.global_role_models
    ADD COLUMN IF NOT EXISTS thinking_disabled boolean NOT NULL DEFAULT true;
