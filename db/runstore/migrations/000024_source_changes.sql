CREATE TABLE public.source_changes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    workspace_id bigint NOT NULL,
    base_revision text NOT NULL,
    verifier text NOT NULL,
    hypothesis text NOT NULL,
    rollback text NOT NULL,
    patch bytea NOT NULL,
    patch_digest text NOT NULL,
    state text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft','checking','verified','failed','blocked','approved','rejected')),
    revision int NOT NULL DEFAULT 1,
    lease_until timestamptz,
    receipt jsonb,
    receipt_digest text,
    approved_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,id),
    UNIQUE(project_id,workspace_id),
    FOREIGN KEY(project_id,workspace_id) REFERENCES public.git_workspaces(project_id,id)
);
CREATE UNIQUE INDEX source_change_inflight ON public.source_changes(project_id) WHERE state='checking';
