-- Planning drafts use a dedicated, non-interactive global model binding.
ALTER TABLE public.global_role_models
    DROP CONSTRAINT global_role_models_role_key_check,
    ADD CONSTRAINT global_role_models_role_key_check
        CHECK (role_key IN ('main','goals','planner','worker','auto','assistant','memory','research_planner'));
INSERT INTO public.global_role_models (role_key) VALUES ('research_planner')
ON CONFLICT (role_key) DO NOTHING;
