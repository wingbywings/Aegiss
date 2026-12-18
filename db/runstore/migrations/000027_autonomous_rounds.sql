ALTER TABLE public.projects ADD COLUMN chat_history jsonb NOT NULL DEFAULT '[]';
ALTER TABLE public.agent_messages ADD COLUMN context_round integer;
ALTER TABLE public.runs
 ADD COLUMN run_mode text NOT NULL DEFAULT 'execute',
 ADD COLUMN plan_round integer NOT NULL DEFAULT 0 CHECK(plan_round BETWEEN 0 AND 6),
 ADD COLUMN feedback text NOT NULL DEFAULT '',
 ADD COLUMN more_work boolean NOT NULL DEFAULT false,
 ADD COLUMN worker_limit smallint NOT NULL DEFAULT 2 CHECK(worker_limit BETWEEN 1 AND 2);
ALTER TABLE public.run_steps ADD COLUMN retired_round integer, ADD COLUMN intermediate boolean NOT NULL DEFAULT false, ADD COLUMN retired boolean NOT NULL DEFAULT false;
