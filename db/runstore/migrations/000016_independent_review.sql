CREATE TABLE public.evidence_packages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    generation bigint NOT NULL,
    digest text NOT NULL CHECK(digest ~ '^[0-9a-f]{64}$'),
    evidence jsonb NOT NULL,
    policy jsonb NOT NULL,
    verdicts jsonb NOT NULL,
    program_passed boolean NOT NULL,
    judges_passed boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,run_id,id),
    UNIQUE(project_id,run_id,generation),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id)
);

CREATE TABLE public.evaluation_reviews (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    package_id bigint NOT NULL,
    decision text NOT NULL CHECK(decision IN ('accept','reject','rework')),
    note text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,run_id,package_id),
    FOREIGN KEY(project_id,run_id,package_id) REFERENCES public.evidence_packages(project_id,run_id,id)
);

ALTER TABLE public.runs ADD COLUMN review_reworks integer NOT NULL DEFAULT 0 CHECK(review_reworks BETWEEN 0 AND 1);
