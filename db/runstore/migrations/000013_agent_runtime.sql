CREATE TABLE public.agent_roles (
    project_id bigint NOT NULL REFERENCES public.projects(id),
    role_key text NOT NULL,
    current_version integer NOT NULL,
    PRIMARY KEY(project_id,role_key)
);
CREATE TABLE public.agent_versions (
    project_id bigint NOT NULL,
    role_key text NOT NULL,
    version integer NOT NULL CHECK(version > 0),
    kind text NOT NULL CHECK(kind IN ('main','planner','subplanner','worker')),
    label text NOT NULL,
    model text NOT NULL DEFAULT '',
    model_locked boolean NOT NULL DEFAULT false,
    PRIMARY KEY(project_id,role_key,version),
    FOREIGN KEY(project_id,role_key) REFERENCES public.agent_roles(project_id,role_key)
);
ALTER TABLE public.agent_roles ADD FOREIGN KEY(project_id,role_key,current_version)
    REFERENCES public.agent_versions(project_id,role_key,version) DEFERRABLE INITIALLY DEFERRED;

CREATE TABLE public.run_role_bindings (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    role_key text NOT NULL,
    version integer NOT NULL,
    PRIMARY KEY(project_id,run_id,role_key),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id),
    FOREIGN KEY(project_id,role_key,version) REFERENCES public.agent_versions(project_id,role_key,version)
);

CREATE TABLE public.agent_sessions (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    parent_id bigint,
    attempt_id bigint,
    role_key text NOT NULL,
    role_version integer NOT NULL,
    run_generation bigint NOT NULL,
    claim_revision bigint NOT NULL,
    path text NOT NULL,
    depth integer NOT NULL CHECK(depth BETWEEN 0 AND 2),
    snapshot jsonb NOT NULL,
    state text NOT NULL DEFAULT 'active' CHECK(state IN ('active','completed','interrupted')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    ended_at timestamptz,
    UNIQUE(project_id,run_id,id),
    UNIQUE(project_id,run_id,claim_revision,path),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id),
    FOREIGN KEY(project_id,run_id,parent_id) REFERENCES public.agent_sessions(project_id,run_id,id),
    FOREIGN KEY(project_id,run_id,attempt_id) REFERENCES public.run_attempts(project_id,run_id,id),
    FOREIGN KEY(project_id,role_key,role_version) REFERENCES public.agent_versions(project_id,role_key,version)
);

CREATE TABLE public.agent_proposals (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    session_id bigint NOT NULL,
    parent_id bigint NOT NULL,
    steps jsonb NOT NULL,
    state text NOT NULL DEFAULT 'proposed' CHECK(state IN ('proposed','committed','discarded')),
    PRIMARY KEY(project_id,run_id,session_id),
    FOREIGN KEY(project_id,run_id,session_id) REFERENCES public.agent_sessions(project_id,run_id,id),
    FOREIGN KEY(project_id,run_id,parent_id) REFERENCES public.agent_sessions(project_id,run_id,id)
);

CREATE TABLE public.agent_messages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    sender_id bigint,
    recipient_id bigint NOT NULL,
    message_key text NOT NULL,
    body text NOT NULL,
    expires_at timestamptz NOT NULL,
    acknowledged_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,run_id,recipient_id,message_key),
    FOREIGN KEY(project_id,run_id,recipient_id) REFERENCES public.agent_sessions(project_id,run_id,id),
    FOREIGN KEY(project_id,run_id,sender_id) REFERENCES public.agent_sessions(project_id,run_id,id)
);

CREATE TABLE public.agent_trace (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    session_id bigint NOT NULL,
    kind text NOT NULL,
    reference text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(project_id,run_id,session_id) REFERENCES public.agent_sessions(project_id,run_id,id)
);
CREATE INDEX agent_trace_run ON public.agent_trace(project_id,run_id,id);

CREATE FUNCTION public.agent_finish_attempt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.state = 'running' AND NEW.state <> 'running' THEN
        WITH closed AS (
            UPDATE public.agent_sessions SET state=CASE WHEN NEW.state IN ('succeeded','failed') THEN 'completed' ELSE 'interrupted' END,
                ended_at=clock_timestamp()
            WHERE project_id=NEW.project_id AND run_id=NEW.run_id AND attempt_id=NEW.id AND state='active'
            RETURNING id
        )
        INSERT INTO public.agent_trace(project_id,run_id,session_id,kind,reference)
        SELECT NEW.project_id,NEW.run_id,id,'attempt.'||NEW.state,NEW.step_key FROM closed;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER agent_finish_attempt AFTER UPDATE OF state ON public.run_attempts
    FOR EACH ROW EXECUTE FUNCTION public.agent_finish_attempt();
