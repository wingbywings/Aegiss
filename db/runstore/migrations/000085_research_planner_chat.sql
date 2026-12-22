ALTER TABLE public.conversations
    DROP CONSTRAINT IF EXISTS conversations_agent_kind_check,
    ADD CONSTRAINT conversations_agent_kind_check
        CHECK (agent_kind IN ('legacy', 'assistant', 'auto', 'research_planner', 'custom')),
    ADD CONSTRAINT research_planner_domain
        CHECK (agent_kind <> 'research_planner' OR (project_id IS NOT NULL AND agent_key = 'research_planner'));

ALTER TABLE public.chat_agents
    DROP CONSTRAINT IF EXISTS chat_agents_agent_key_check,
    ADD CONSTRAINT chat_agents_agent_key_check
        CHECK (agent_key NOT IN ('auto', 'assistant', 'research_planner'));
