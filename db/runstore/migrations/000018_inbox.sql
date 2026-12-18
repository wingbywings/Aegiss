CREATE TABLE public.inbox_items (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    event_id bigint NOT NULL REFERENCES public.run_events(id),
    kind text NOT NULL,
    read_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,id),
    UNIQUE(event_id),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id)
);
CREATE INDEX inbox_project_order ON public.inbox_items(project_id,id);

CREATE TABLE public.channel_deliveries (
    project_id bigint NOT NULL,
    inbox_id bigint NOT NULL,
    channel text NOT NULL,
    state text NOT NULL CHECK(state IN ('sending','retry','delivered','failed')),
    attempts int NOT NULL DEFAULT 1,
    next_try timestamptz NOT NULL,
    PRIMARY KEY(project_id,inbox_id,channel),
    FOREIGN KEY(project_id,inbox_id) REFERENCES public.inbox_items(project_id,id)
);
CREATE TABLE public.channel_callbacks (
    project_id bigint NOT NULL,
    channel text NOT NULL,
    event_key text NOT NULL,
    request_hash bytea NOT NULL,
    result jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(project_id,channel,event_key),
    FOREIGN KEY(project_id) REFERENCES public.projects(id)
);

CREATE FUNCTION public.aegiss_create_inbox_item() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.kind IN ('run.waiting','run.blocked','run.review_needed','run.failed','run.completed','run.review_rejected','run.approval_changed')
       OR (NEW.kind='run.plan_resolved' AND NEW.payload->>'state'='blocked') THEN
        INSERT INTO public.inbox_items(project_id,run_id,event_id,kind)
        VALUES(NEW.project_id,NEW.run_id,NEW.id,NEW.kind) ON CONFLICT DO NOTHING;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER aegiss_create_inbox_item AFTER INSERT ON public.run_events
    FOR EACH ROW EXECUTE FUNCTION public.aegiss_create_inbox_item();
