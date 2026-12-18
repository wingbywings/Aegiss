-- NULL follows project role permissions, [] hides the skill from all roles.
ALTER TABLE public.skill_candidates
    ADD COLUMN visible_agents jsonb CHECK (jsonb_typeof(visible_agents) = 'array'),
    ADD COLUMN visibility_revision bigint NOT NULL DEFAULT 1 CHECK (visibility_revision > 0);

-- A planner can send the same guide on multiple turns in one session.
CREATE UNIQUE INDEX agent_trace_skill_load ON public.agent_trace(project_id,session_id,reference)
    WHERE kind IN ('skill.pinned','skill.guidance');
CREATE INDEX agent_trace_browser_start ON public.agent_trace(project_id,session_id)
    WHERE kind='browser.started';
