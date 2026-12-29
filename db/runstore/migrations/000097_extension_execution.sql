-- Isolated capability grants. Neither event metadata nor a general webhook
-- can select an account, an execution template or an amount.
CREATE TABLE public.extension_policies (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
 extension_id bigint NOT NULL,
 extension_revision bigint NOT NULL,
 task_id bigint NOT NULL,
 task_revision bigint NOT NULL,
 mode text NOT NULL CHECK(mode IN ('live','simulate')),
 kind text NOT NULL,
 config jsonb NOT NULL CHECK(jsonb_typeof(config)='object'),
 binding text NOT NULL DEFAULT '',
 enabled boolean NOT NULL DEFAULT true,
 revision bigint NOT NULL DEFAULT 1,
 expires_at timestamptz NOT NULL,
 max_micros bigint NOT NULL CHECK(max_micros>0),
 reserved_micros bigint NOT NULL DEFAULT 0 CHECK(reserved_micros>=0 AND reserved_micros<=max_micros),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(project_id,id),
 FOREIGN KEY(project_id,extension_id) REFERENCES public.domain_extensions(project_id,id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX extension_source_exclusive ON public.extension_policies(extension_id) WHERE enabled;
CREATE TABLE public.extension_runs (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 project_id bigint NOT NULL,
 policy_id bigint NOT NULL,
 event_id bigint NOT NULL UNIQUE,
 revision bigint NOT NULL DEFAULT 1,
 state text NOT NULL CHECK(state IN ('queued','reserved','submitting','unknown','partial','in_transit','settled','rejected','simulated','expired')),
 details jsonb NOT NULL DEFAULT '{}',
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 FOREIGN KEY(project_id,policy_id) REFERENCES public.extension_policies(project_id,id) ON DELETE CASCADE,
 FOREIGN KEY(project_id,event_id) REFERENCES public.extension_events(project_id,id) ON DELETE CASCADE
);
CREATE INDEX extension_pending_runs ON public.extension_runs(id) WHERE state='queued';
CREATE INDEX extension_runs_by_policy ON public.extension_runs(policy_id,id DESC);
-- Re-enabling Turbo or restarting a task never resurrects an earlier grant.
CREATE FUNCTION public.expire_task_grants() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE public.extension_policies SET enabled=false,revision=revision+1
 WHERE task_id=OLD.id AND mode='live' AND enabled;
 RETURN NULL;
END $$;
CREATE TRIGGER expire_task_grants AFTER UPDATE OF status,revision,turbo_mode,restricted_writes ON public.explorations
 FOR EACH ROW WHEN (NEW.status<>'open' OR NOT NEW.turbo_mode OR NEW.restricted_writes OR NEW.revision<>OLD.revision)
 EXECUTE FUNCTION public.expire_task_grants();
CREATE TRIGGER drop_task_grants AFTER DELETE ON public.explorations
 FOR EACH ROW EXECUTE FUNCTION public.expire_task_grants();
