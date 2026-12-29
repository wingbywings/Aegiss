-- Keep the original task number after task cleanup. A proposal is a snapshot,
-- not a live task dependency. Check ownership at creation and review time.
CREATE TABLE public.git_proposals (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    task_id bigint NOT NULL CHECK (task_id>0),
    name text NOT NULL,
    source_path text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('file','material')),
    content bytea NOT NULL CHECK (octet_length(content)<=8388608),
    digest text NOT NULL CHECK (digest=encode(sha256(content),'hex')),
    base_oid text NOT NULL CHECK (base_oid='' OR base_oid ~ '^[0-9a-f]{40}$'),
    branch_oid text NOT NULL CHECK (branch_oid ~ '^[0-9a-f]{40}$'),
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','merged','rejected')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX git_proposals_project ON public.git_proposals(project_id,id DESC);
