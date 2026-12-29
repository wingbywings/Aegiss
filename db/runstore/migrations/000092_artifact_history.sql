-- Project row locks serialize event sequence allocation with artifact writes.
-- Snapshots are immutable. Projection may subsequently record commit_oid or excluded.
CREATE TABLE public.domain_artifact_history (
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    seq bigint NOT NULL CHECK (seq > 0),
    artifact_id bigint NOT NULL,
    op text NOT NULL CHECK (op IN ('publish', 'meta', 'withdraw')),
    name text NOT NULL,
    source_path text NOT NULL,
    kind text NOT NULL,
    digest text NOT NULL,
    version integer NOT NULL CHECK (version > 0),
    at timestamptz NOT NULL,
    commit_oid text,
    excluded text,
    PRIMARY KEY (project_id, seq),
    FOREIGN KEY (project_id, artifact_id) REFERENCES public.domain_artifacts(project_id, id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX domain_artifact_history_publish
    ON public.domain_artifact_history(project_id, artifact_id) WHERE op='publish';
CREATE INDEX domain_artifact_history_by_artifact
    ON public.domain_artifact_history(project_id, artifact_id, seq);
CREATE UNIQUE INDEX domain_artifact_history_oid ON public.domain_artifact_history(project_id,commit_oid) WHERE commit_oid IS NOT NULL;
CREATE INDEX domain_artifact_history_pending ON public.domain_artifact_history(project_id) WHERE commit_oid IS NULL;
