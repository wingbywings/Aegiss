ALTER TABLE public.skill_candidates
    ADD COLUMN review_state text NOT NULL DEFAULT 'candidate' CHECK (review_state IN ('candidate','enabled','rejected','revoked')),
    ADD COLUMN review_revision bigint NOT NULL DEFAULT 1 CHECK (review_revision > 0),
    ADD UNIQUE (project_id,id);

CREATE UNIQUE INDEX one_enabled_skill_name
    ON public.skill_candidates(project_id,(manifest->>'name'))
    WHERE review_state='enabled';

CREATE TABLE public.skill_reviews (
    project_id bigint NOT NULL,
    skill_id bigint NOT NULL,
    review_revision bigint NOT NULL,
    archive_sha256 text NOT NULL CHECK (archive_sha256 ~ '^[0-9a-f]{64}$'),
    decision text NOT NULL CHECK (decision IN ('enabled','rejected','revoked')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (project_id,skill_id,review_revision),
    FOREIGN KEY (project_id,skill_id) REFERENCES public.skill_candidates(project_id,id)
);
