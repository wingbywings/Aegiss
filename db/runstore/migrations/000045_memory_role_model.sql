ALTER TABLE public.global_role_models
    DROP CONSTRAINT global_role_models_role_key_check,
    ADD CONSTRAINT global_role_models_role_key_check
        CHECK (role_key IN ('main','planner','worker','memory'));

-- Existing installations used the instance default for manual memory entry.
INSERT INTO public.global_role_models (role_key) VALUES ('memory');
