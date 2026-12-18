ALTER TABLE public.projects
    ADD COLUMN control_policy_revision bigint NOT NULL DEFAULT 1 CHECK (control_policy_revision > 0),
    ADD COLUMN control_pause text NOT NULL DEFAULT 'allow' CHECK (control_pause IN ('allow','ask','deny')),
    ADD COLUMN control_resume text NOT NULL DEFAULT 'allow' CHECK (control_resume IN ('allow','ask','deny')),
    ADD COLUMN control_cancel text NOT NULL DEFAULT 'allow' CHECK (control_cancel IN ('allow','ask','deny'));

CREATE TABLE public.run_control_operations (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL,
    run_id bigint NOT NULL,
    request_key text NOT NULL CHECK (length(request_key) BETWEEN 1 AND 128),
    actor text NOT NULL,
    run_revision bigint NOT NULL CHECK (run_revision > 0),
    policy_revision bigint NOT NULL CHECK (policy_revision > 0),
    action text NOT NULL CHECK (action IN ('pause','resume','cancel')),
    reason text NOT NULL,
    state text NOT NULL CHECK (state IN ('pending','approved','rejected','revoked','applied')),
    binding_digest text CHECK (binding_digest ~ '^[0-9a-f]{64}$'),
    expires_at timestamptz,
    decided_by smallint REFERENCES public.accounts(id),
    decided_at timestamptz,
    revoked_at timestamptz,
    applied_at timestamptz,
    result jsonb,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (project_id,run_id,request_key),
    FOREIGN KEY (project_id,run_id) REFERENCES public.runs(project_id,id),
    CHECK ((binding_digest IS NULL) = (expires_at IS NULL)),
    CHECK (binding_digest IS NOT NULL OR state = 'applied'),
    CHECK ((state = 'applied') = (result IS NOT NULL AND applied_at IS NOT NULL)),
    CHECK ((decided_by IS NULL) = (decided_at IS NULL))
);

CREATE INDEX run_control_approval_list ON public.run_control_operations(project_id,run_id,id DESC)
WHERE binding_digest IS NOT NULL;
