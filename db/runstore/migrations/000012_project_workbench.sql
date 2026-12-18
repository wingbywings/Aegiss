ALTER TABLE public.uploads ADD COLUMN display_name text NOT NULL DEFAULT '';

CREATE TABLE public.project_entities (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    kind text NOT NULL CHECK (kind IN ('git_file','upload','app_assessment','memory_note')),
    source_key text NOT NULL,
    UNIQUE (project_id, kind, source_key),
    UNIQUE (project_id, id)
);

CREATE TABLE public.project_entity_versions (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    entity_id bigint NOT NULL,
    version_key text NOT NULL,
    evidence jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, entity_id, version_key),
    UNIQUE (project_id, id),
    FOREIGN KEY (project_id, entity_id) REFERENCES public.project_entities(project_id, id)
);

CREATE TABLE public.project_entity_links (
    project_id bigint NOT NULL,
    anchor_id bigint NOT NULL,
    target_id bigint NOT NULL,
    relation text NOT NULL CHECK (relation IN ('feature','code','website','experience','privacy','promotion')),
    PRIMARY KEY (project_id, anchor_id, target_id, relation),
    FOREIGN KEY (project_id, anchor_id) REFERENCES public.project_entity_versions(project_id, id),
    FOREIGN KEY (project_id, target_id) REFERENCES public.project_entity_versions(project_id, id)
);

CREATE TABLE public.app_changes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    assessment_id bigint NOT NULL,
    workspace_id bigint NOT NULL,
    selection_sha256 text NOT NULL,
    selection jsonb NOT NULL,
    verifier text NOT NULL,
    state text NOT NULL DEFAULT 'selected'
        CHECK (state IN ('selected','verifying','verified','failed','blocked','accepted','rejected')),
    receipt jsonb,
    started_at timestamptz,
    UNIQUE (project_id, id),
    UNIQUE (project_id, workspace_id),
    FOREIGN KEY (project_id, assessment_id) REFERENCES public.project_entity_versions(project_id, id),
    FOREIGN KEY (project_id, workspace_id) REFERENCES public.git_workspaces(project_id, id)
);

CREATE TABLE public.task_transfer_notes (
    project_id bigint NOT NULL,
    task_id bigint NOT NULL,
    note_id bigint NOT NULL,
    PRIMARY KEY (project_id, task_id, note_id),
    FOREIGN KEY (project_id, task_id) REFERENCES public.tasks(project_id, id),
    FOREIGN KEY (project_id, note_id) REFERENCES public.project_entity_versions(project_id, id)
);
