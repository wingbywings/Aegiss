CREATE TABLE public.mcp_document_approvals (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    provider text NOT NULL CHECK (provider IN ('http','stdio')),
    binding text NOT NULL CHECK (binding ~ '^[0-9a-f]{64}$'),
    catalog_sha256 text NOT NULL CHECK (catalog_sha256 ~ '^[0-9a-f]{64}$'),
    document_id text NOT NULL CHECK (document_id ~ '^[a-zA-Z0-9][a-zA-Z0-9_-]{0,95}$'),
    state text NOT NULL DEFAULT 'prepared'
        CHECK (state IN ('prepared','dispatched','succeeded','failed','schema_changed','revoked','expired')),
    expires_at timestamptz NOT NULL DEFAULT clock_timestamp() + interval '10 minutes',
    result_text text NOT NULL DEFAULT '' CHECK (octet_length(result_text)<=65536),
    CHECK (state='succeeded' OR result_text='')
);
