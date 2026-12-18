-- Existing grants keep their scope. Deleted domains never widen a scoped service.
ALTER TABLE public.mcp_servers
    ADD COLUMN project_ids jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(project_ids)='array'),
    ADD COLUMN save_snapshots boolean NOT NULL DEFAULT false,
    ADD COLUMN bearer_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN bearer_version bigint NOT NULL DEFAULT 0,
    ADD CONSTRAINT mcp_bearer_scope CHECK ((bearer_id=0 AND bearer_version=0) OR
        (bearer_id>0 AND bearer_version>0 AND jsonb_array_length(project_ids)=1 AND
         transport IN ('http','sse') AND NOT insecure AND lower(url) LIKE 'https://%')),
    ADD CONSTRAINT mcp_snapshot_scope CHECK (NOT save_snapshots OR jsonb_array_length(project_ids)>0);
