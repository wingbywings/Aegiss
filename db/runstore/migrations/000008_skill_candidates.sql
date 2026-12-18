CREATE TABLE public.skill_candidates (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    upload_id bigint NOT NULL,
    archive_sha256 text NOT NULL CHECK (archive_sha256 ~ '^[0-9a-f]{64}$'),
    manifest jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (project_id,archive_sha256),
    FOREIGN KEY (project_id,upload_id) REFERENCES public.uploads(project_id,id)
);

CREATE INDEX skill_candidates_by_project ON public.skill_candidates(project_id,id);
