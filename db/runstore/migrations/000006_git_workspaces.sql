CREATE TABLE public.git_workspaces (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    base_revision text NOT NULL CHECK (base_revision ~ '^([0-9a-f]{40}|[0-9a-f]{64})$'),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (project_id,id)
);

CREATE INDEX git_workspaces_by_project ON public.git_workspaces(project_id,id);

CREATE TABLE public.git_workspace_files (
    project_id bigint NOT NULL,
    workspace_id bigint NOT NULL,
    path text NOT NULL,
    base_mode text NOT NULL CHECK (base_mode IN ('','100644','100755')),
    base_content bytea NOT NULL CHECK (octet_length(base_content)<=1048576),
    candidate_mode text NOT NULL CHECK (candidate_mode IN ('100644','100755')),
    candidate_content bytea NOT NULL CHECK (octet_length(candidate_content)<=1048576),
    PRIMARY KEY (project_id,workspace_id,path),
    FOREIGN KEY (project_id,workspace_id) REFERENCES public.git_workspaces(project_id,id)
);
