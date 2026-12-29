DROP TRIGGER IF EXISTS expire_task_grants ON public.explorations;
DROP TRIGGER IF EXISTS drop_task_grants ON public.explorations;
DROP FUNCTION IF EXISTS public.expire_task_grants();
DROP TABLE IF EXISTS public.extension_runs;
DROP TABLE IF EXISTS public.extension_policies;
