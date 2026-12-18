CREATE TABLE public.git_direct_writes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    workspace_id bigint NOT NULL,
    token text NOT NULL UNIQUE,
    path text NOT NULL,
    base_mode text NOT NULL CHECK (base_mode IN ('','100644','100755')),
    base_content bytea NOT NULL CHECK (octet_length(base_content)<=1048576),
    candidate_mode text NOT NULL CHECK (candidate_mode IN ('100644','100755')),
    candidate_content bytea NOT NULL CHECK (octet_length(candidate_content)<=1048576),
    state text NOT NULL DEFAULT 'prepared'
        CHECK (state IN ('prepared','dispatched','applied','conflict','unknown','unavailable','expired','revoked','resolved')),
    resolution text NOT NULL DEFAULT '' CHECK (resolution IN ('','kept_current','restored_previous')),
    expires_at timestamptz NOT NULL DEFAULT clock_timestamp() + interval '10 minutes',
    FOREIGN KEY (project_id,workspace_id) REFERENCES public.git_workspaces(project_id,id)
);

CREATE INDEX git_direct_unresolved ON public.git_direct_writes(project_id)
    WHERE state = 'unknown';
