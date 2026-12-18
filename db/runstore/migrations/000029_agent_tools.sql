-- NULL follows the built-in role defaults. An empty array disables all tools.
ALTER TABLE public.agent_versions ADD COLUMN tools jsonb
    CHECK (tools IS NULL OR jsonb_typeof(tools)='array');

-- Project-wide tool overrides are sparse. New built-ins use their code defaults.
ALTER TABLE public.projects
 ADD COLUMN agent_tool_revision integer NOT NULL DEFAULT 1,
 ADD COLUMN agent_tool_settings jsonb NOT NULL DEFAULT '{}' CHECK(jsonb_typeof(agent_tool_settings)='object');
