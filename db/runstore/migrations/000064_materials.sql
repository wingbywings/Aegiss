-- Keep the original bytes and digest immutable. Parsed text has its own byte offsets.
ALTER TABLE public.domain_artifacts
    ADD COLUMN IF NOT EXISTS body text CHECK (octet_length(body)<=33554432),
    ADD COLUMN IF NOT EXISTS is_material boolean NOT NULL DEFAULT false;

-- Before v64, non-task publications came from the workspace or an MCP call.
UPDATE public.domain_artifacts SET is_material=true
WHERE source_task IS NULL AND NOT (summary='MCP' AND source_path ~ '^mcp/[0-9]+/[0-9]+$');
CREATE INDEX IF NOT EXISTS domain_active_materials ON public.domain_artifacts(project_id,id DESC)
    WHERE is_material AND withdrawn_at IS NULL;
