ALTER TABLE public.tasks
 ADD COLUMN display_name text NOT NULL DEFAULT '',
 ADD COLUMN remark text NOT NULL DEFAULT '',
 ADD COLUMN category text NOT NULL DEFAULT '',
 ADD COLUMN pinned boolean NOT NULL DEFAULT false,
 ADD COLUMN deleted_at timestamptz,
 ADD COLUMN edit_version integer NOT NULL DEFAULT 1,
 ADD COLUMN model_chain jsonb NOT NULL DEFAULT '[]',
 ADD COLUMN timeout_minutes integer NOT NULL DEFAULT 0,
 ADD COLUMN worker_override smallint NOT NULL DEFAULT 0 CHECK(worker_override BETWEEN 0 AND 2);

CREATE TABLE public.task_preferences (
 id integer PRIMARY KEY CHECK(id=1),
 version integer NOT NULL DEFAULT 1,
 max_running integer NOT NULL DEFAULT 0 CHECK(max_running BETWEEN 0 AND 1000),
 templates jsonb NOT NULL DEFAULT '[]',
 categories jsonb NOT NULL DEFAULT '[]'
);
INSERT INTO public.task_preferences(id) VALUES(1);

CREATE TABLE public.chat_threads (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 project_id bigint NOT NULL REFERENCES public.projects(id),
 title text NOT NULL, agent text NOT NULL, model text NOT NULL,
 history jsonb NOT NULL DEFAULT '[]',
 updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX chat_threads_recent ON public.chat_threads(project_id,updated_at DESC);
CREATE INDEX task_run_events_recent ON public.run_events(project_id,run_id,created_at DESC);
CREATE INDEX model_task_usage ON public.model_calls(project_id,run_id);
CREATE INDEX active_task_runs ON public.runs(state,id) WHERE state IN ('running','planning','evaluating');
ALTER TABLE public.runs ADD COLUMN window_end timestamptz, ADD COLUMN started_work_at timestamptz;
UPDATE public.runs SET started_work_at=created_at WHERE state IN ('running','planning','evaluating');

-- Prevent forks and other alternate entry points from reviving a removed task.
CREATE FUNCTION public.guard_task_run() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF (SELECT state FROM public.tasks WHERE project_id=NEW.project_id AND id=NEW.task_id FOR SHARE)='archived' THEN
  RAISE EXCEPTION 'archived task' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER task_run_guard BEFORE INSERT ON public.runs FOR EACH ROW EXECUTE FUNCTION public.guard_task_run();

ALTER TABLE public.agent_messages ADD COLUMN attachment_id bigint,
 ADD FOREIGN KEY(project_id,attachment_id) REFERENCES public.uploads(project_id,id);
