ALTER TABLE public.conversations
    ADD COLUMN instance_model_id text NOT NULL DEFAULT '',
    ADD CONSTRAINT conversation_model_source CHECK (instance_model_id = '' OR llm_profile_id IS NULL);
