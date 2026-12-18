CREATE TABLE public.run_checkpoints (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    run_revision bigint NOT NULL,
    event_seq bigint NOT NULL,
    manifest jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (project_id,id),
    FOREIGN KEY (project_id,run_id) REFERENCES public.runs(project_id,id)
);
CREATE INDEX run_checkpoints_by_run ON public.run_checkpoints(project_id,run_id,id);

ALTER TABLE public.runs ADD COLUMN parent_checkpoint_id bigint;
ALTER TABLE public.runs ADD CONSTRAINT runs_checkpoint_project
    FOREIGN KEY (project_id,parent_checkpoint_id) REFERENCES public.run_checkpoints(project_id,id);
