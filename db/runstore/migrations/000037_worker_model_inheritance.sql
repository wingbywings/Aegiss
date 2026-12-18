-- Explicit opt-in preserves existing slots that intentionally use the instance default.
ALTER TABLE public.agent_versions ADD COLUMN inherit_worker boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT worker_model_inheritance CHECK (
        NOT inherit_worker OR (kind='worker' AND role_key ~ '^worker[.][0-9]+$' AND model='' AND NOT model_locked)
    );

-- Legacy zero prices meant unknown. Only an explicit pair of zeroes means free.
ALTER TABLE public.llm_profiles ADD COLUMN priced boolean NOT NULL DEFAULT false;
UPDATE public.llm_profiles SET priced=true WHERE input_micros>0 OR output_micros>0;
