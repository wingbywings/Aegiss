-- Retain historical review records. No catalog request can be completed after retirement.
UPDATE public.mcp_document_approvals SET state='revoked' WHERE state IN ('prepared','dispatched');

ALTER TABLE public.domain_profiles
    DROP COLUMN IF EXISTS catalog_http,
    DROP COLUMN IF EXISTS catalog_stdio;

-- Access belongs to each binding. A definition never pre-authorizes a new domain.
ALTER TABLE public.mcp_servers ALTER COLUMN visible_agents SET DEFAULT '[]'::jsonb;
UPDATE public.mcp_servers SET visible_agents='[]' WHERE project_id IS NULL;
