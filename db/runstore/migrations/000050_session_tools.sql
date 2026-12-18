-- A missing role follows the runtime defaults. An empty list disables all tools.
ALTER TABLE public.projects
 ADD COLUMN session_tools jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(session_tools) = 'object'),
 ADD COLUMN session_tools_revision integer NOT NULL DEFAULT 1;
