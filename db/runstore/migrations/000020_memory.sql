CREATE TABLE public.memories (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id),
    stable_key text NOT NULL,
    revision int NOT NULL DEFAULT 1,
    locked boolean NOT NULL DEFAULT false,
    UNIQUE(project_id,id),
    UNIQUE(project_id,stable_key)
);

CREATE TABLE public.memory_versions (
    project_id bigint NOT NULL,
    memory_id bigint NOT NULL,
    revision int NOT NULL,
    title text NOT NULL,
    body text NOT NULL,
    classification text NOT NULL CHECK(classification IN ('fact','preference','decision','counterexample')),
    conditions text NOT NULL,
    source text NOT NULL CHECK(source IN ('owner','curator','legacy_note')),
    source_run bigint,
    source_entity bigint,
    source_digest text NOT NULL,
    valid_until timestamptz,
    retired boolean NOT NULL DEFAULT false,
    locked boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(project_id,memory_id,revision),
    FOREIGN KEY(project_id,memory_id) REFERENCES public.memories(project_id,id),
    FOREIGN KEY(project_id,source_run) REFERENCES public.runs(project_id,id),
    FOREIGN KEY(project_id,source_entity) REFERENCES public.project_entity_versions(project_id,id),
    CHECK(classification<>'counterexample' OR conditions<>'')
);

CREATE TABLE public.memory_proposals (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    memory_id bigint NOT NULL,
    base_revision int NOT NULL,
    origin_revision int NOT NULL,
    payload jsonb NOT NULL,
    source text NOT NULL CHECK(source IN ('curator','file')),
    source_run bigint,
    source_digest text NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','accepted','dismissed')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    resolved_at timestamptz,
    FOREIGN KEY(project_id,memory_id,origin_revision) REFERENCES public.memory_versions(project_id,memory_id,revision),
    FOREIGN KEY(project_id,memory_id,base_revision) REFERENCES public.memory_versions(project_id,memory_id,revision),
    FOREIGN KEY(project_id,source_run) REFERENCES public.runs(project_id,id)
);
CREATE INDEX memory_pending ON public.memory_proposals(project_id,memory_id,base_revision) WHERE state='pending';

CREATE TABLE public.memory_contexts (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    generation bigint NOT NULL,
    PRIMARY KEY(project_id,run_id,generation),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id)
);
CREATE TABLE public.memory_uses (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    generation bigint NOT NULL,
    position int NOT NULL,
    memory_id bigint NOT NULL,
    revision int NOT NULL,
    PRIMARY KEY(project_id,run_id,generation,memory_id),
    FOREIGN KEY(project_id,run_id,generation) REFERENCES public.memory_contexts(project_id,run_id,generation),
    FOREIGN KEY(project_id,memory_id,revision) REFERENCES public.memory_versions(project_id,memory_id,revision)
);
CREATE INDEX memory_reference_lookup ON public.memory_uses(project_id,memory_id,revision,run_id);

CREATE TABLE public.memory_rechecks (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    source_run bigint NOT NULL,
    memory_id bigint NOT NULL,
    previous_revision int NOT NULL,
    current_revision int NOT NULL,
    PRIMARY KEY(project_id,run_id),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id),
    FOREIGN KEY(project_id,source_run) REFERENCES public.runs(project_id,id),
    FOREIGN KEY(project_id,memory_id,previous_revision) REFERENCES public.memory_versions(project_id,memory_id,revision),
    FOREIGN KEY(project_id,memory_id,current_revision) REFERENCES public.memory_versions(project_id,memory_id,revision)
);

CREATE TABLE public.memory_settings (
    project_id bigint PRIMARY KEY REFERENCES public.projects(id),
    curator_enabled boolean NOT NULL DEFAULT false,
    curator_after bigint NOT NULL DEFAULT 0,
    projection_revision bigint NOT NULL DEFAULT 1,
    projected_revision bigint NOT NULL DEFAULT 0,
    active_binding text,
    active_dimensions int,
    CHECK((active_binding IS NULL)=(active_dimensions IS NULL))
);

CREATE INDEX memory_completed_events ON public.run_events(project_id,id) WHERE kind='run.completed';

CREATE TABLE public.memory_curator_events (
    event_id bigint PRIMARY KEY REFERENCES public.run_events(id),
    project_id bigint NOT NULL REFERENCES public.projects(id)
);

INSERT INTO public.memories(project_id,stable_key)
SELECT v.project_id,'note/'||v.id FROM public.project_entity_versions v
JOIN public.project_entities e ON (e.project_id,e.id)=(v.project_id,v.entity_id)
WHERE e.kind='memory_note' AND length(v.evidence->>'title')>0 AND length(v.evidence->>'text')>0;
INSERT INTO public.memory_versions(project_id,memory_id,revision,title,body,classification,conditions,source,source_entity,source_digest)
SELECT v.project_id,m.id,1,v.evidence->>'title',v.evidence->>'text','fact','','legacy_note',v.id,v.version_key
FROM public.project_entity_versions v JOIN public.memories m ON m.project_id=v.project_id AND m.stable_key='note/'||v.id;
INSERT INTO public.memory_settings(project_id) SELECT DISTINCT project_id FROM public.memories;
