ALTER TABLE public.global_role_models
    DROP CONSTRAINT global_role_models_role_key_check,
    ADD CONSTRAINT global_role_models_role_key_check
        CHECK (role_key IN ('main','goals','planner','worker','auto','assistant','memory')),
    ADD COLUMN session_tools jsonb CHECK (jsonb_typeof(session_tools) = 'array'),
    ADD COLUMN tools_revision integer NOT NULL DEFAULT 1 CHECK (tools_revision > 0);

-- Preserve the previous route once on upgrade. Future edits are independent.
INSERT INTO public.global_role_models (role_key, model, model_locked)
SELECT 'goals', model, model_locked FROM public.global_role_models WHERE role_key='planner';
INSERT INTO public.global_role_models (role_key) VALUES ('auto'), ('assistant');
