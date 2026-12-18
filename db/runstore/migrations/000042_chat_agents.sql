CREATE TABLE public.chat_agents (
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    agent_key text NOT NULL CHECK (agent_key NOT IN ('auto', 'assistant')),
    name text NOT NULL,
    prompt text NOT NULL,
    llm_profile_id bigint REFERENCES public.llm_profiles(id) ON DELETE SET NULL,
    PRIMARY KEY (project_id, agent_key)
);

-- Older clients could put any string (including 'auto') in agent_key.
-- Only an explicitly bound expert conversation may receive platform tools.
ALTER TABLE public.conversations
    ADD COLUMN agent_kind text NOT NULL DEFAULT 'legacy'
        CHECK (agent_kind IN ('legacy', 'assistant', 'auto', 'custom')),
    ADD COLUMN agent_name text NOT NULL DEFAULT '',
    ADD COLUMN agent_prompt text NOT NULL DEFAULT '',
    ADD CONSTRAINT expert_domain CHECK (agent_kind <> 'auto' OR (project_id IS NOT NULL AND agent_key = 'auto'));
