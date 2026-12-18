-- Linked profiles keep credentials and endpoint settings in the instance.
ALTER TABLE public.llm_profiles
    ADD COLUMN instance_model_id text UNIQUE,
    ADD CONSTRAINT llm_link_no_credentials CHECK (
        instance_model_id IS NULL OR (api_key IS NULL AND proxy IS NULL AND base_url IS NULL)
    );
