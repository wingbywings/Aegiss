-- Preserve connections and their IDs. Scope changes must never turn a local
-- grant into permission to use that account in every domain.
DO $$
DECLARE
    item record;
    candidate text;
    suffix text;
BEGIN
    FOR item IN SELECT id, name FROM public.mcp_servers WHERE project_id IS NOT NULL ORDER BY id LOOP
        candidate := item.name;
        IF EXISTS (SELECT FROM public.mcp_servers WHERE project_id IS NULL AND name=candidate) THEN
            suffix := '_' || item.id;
            candidate := left(item.name, 24) || suffix;
            WHILE EXISTS (SELECT FROM public.mcp_servers WHERE name=candidate) LOOP
                candidate := 'mcp_' || replace(gen_random_uuid()::text,'-','');
            END LOOP;
        END IF;
        UPDATE public.mcp_servers SET project_id=NULL, name=candidate, tools_cache='[]' WHERE id=item.id;
    END LOOP;
END $$;

DROP TABLE public.domain_mcp_bindings;
ALTER TABLE public.mcp_servers
    DROP COLUMN project_id, DROP COLUMN visible_agents,
    ADD UNIQUE(name), ADD COLUMN stamp uuid NOT NULL DEFAULT gen_random_uuid();
ALTER TABLE public.domain_mcp_calls ALTER COLUMN project_id DROP NOT NULL;
ALTER TABLE public.global_role_models ADD COLUMN mcp_revision integer NOT NULL DEFAULT 1;
ALTER TABLE public.chat_agents
    ADD COLUMN mcp_revision integer NOT NULL DEFAULT 1,
    ADD COLUMN instance_id uuid NOT NULL DEFAULT gen_random_uuid();

-- Keep the identity of the template captured when the conversation was opened.
-- Reusing a deleted template's key must not authorize its old transcripts.
ALTER TABLE public.conversations ADD COLUMN agent_instance_id uuid;
UPDATE public.conversations c SET agent_instance_id=a.instance_id
FROM public.chat_agents a
WHERE c.agent_kind='custom' AND c.project_id=a.project_id AND c.agent_key=a.agent_key
  AND c.agent_prompt=a.prompt AND c.agent_name=a.name;

-- Only custom agents need a project id to identify their template. The service
-- itself is always global. Removing a template revokes its grants.
CREATE TABLE public.mcp_agent_bindings (
    server_id bigint NOT NULL REFERENCES public.mcp_servers(id) ON DELETE CASCADE,
    project_id bigint,
    agent_key text NOT NULL,
    tools jsonb CHECK (jsonb_typeof(tools)='array' AND jsonb_array_length(tools)>0),
    stamp uuid NOT NULL DEFAULT gen_random_uuid(),
    FOREIGN KEY(project_id,agent_key) REFERENCES public.chat_agents(project_id,agent_key) ON DELETE CASCADE,
    CHECK ((project_id IS NULL) = (agent_key IN ('mainagent','goals','planner','worker','auto','assistant'))),
    UNIQUE NULLS NOT DISTINCT (agent_key,project_id,server_id)
);
