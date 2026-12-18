CREATE TABLE public.budget_accounts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint REFERENCES public.projects(id),
    scope text NOT NULL CHECK(scope IN ('system','project','task','run','role')),
    subject text NOT NULL,
    revision integer NOT NULL DEFAULT 1,
    limit_micros bigint NOT NULL CHECK(limit_micros BETWEEN 0 AND 1000000000000000),
    used_micros bigint NOT NULL DEFAULT 0 CHECK(used_micros>=0),
    held_micros bigint NOT NULL DEFAULT 0 CHECK(held_micros>=0),
    UNIQUE NULLS NOT DISTINCT(project_id,scope,subject),
    CHECK((project_id IS NULL)=(scope='system')),
    CHECK(used_micros+held_micros<=limit_micros)
);

CREATE TABLE public.model_calls (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    session_id bigint NOT NULL,
    call_key text NOT NULL,
    model text NOT NULL,
    state text NOT NULL CHECK(state IN ('reserved','settled','unknown')),
    reserved_micros bigint NOT NULL,
    used_micros bigint,
    pricing jsonb NOT NULL,
    usage jsonb,
    response text,
    reason text NOT NULL DEFAULT '',
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(project_id,run_id,call_key),
    UNIQUE(project_id,id),
    FOREIGN KEY(project_id,run_id,session_id) REFERENCES public.agent_sessions(project_id,run_id,id)
);
CREATE TABLE public.model_reservations (
    project_id bigint NOT NULL,
    call_id bigint NOT NULL,
    account_id bigint NOT NULL REFERENCES public.budget_accounts(id),
    amount_micros bigint NOT NULL,
    PRIMARY KEY(project_id,call_id,account_id),
    FOREIGN KEY(project_id,call_id) REFERENCES public.model_calls(project_id,id)
);
CREATE TABLE public.run_waits (
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    kind text NOT NULL CHECK(kind IN ('budget','stalled','model')),
    reason text NOT NULL,
    account_id bigint REFERENCES public.budget_accounts(id),
    needed bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(project_id,run_id),
    FOREIGN KEY(project_id,run_id) REFERENCES public.runs(project_id,id)
);
