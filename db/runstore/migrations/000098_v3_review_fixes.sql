-- V3 review fix: ensure deleting or revising a task also disables simulate
-- policies so they do not hold extension_source_exclusive until expiry.
CREATE OR REPLACE FUNCTION public.expire_task_grants() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
 drop_all boolean := (TG_OP = 'DELETE');
BEGIN
 IF NOT drop_all THEN
  drop_all := (NEW.revision <> OLD.revision);
 END IF;
 UPDATE public.extension_policies SET enabled=false,revision=revision+1
 WHERE task_id=OLD.id AND enabled AND (mode='live' OR drop_all);
 RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS expire_task_grants ON public.explorations;
CREATE TRIGGER expire_task_grants AFTER UPDATE OF status,revision,turbo_mode,restricted_writes ON public.explorations
 FOR EACH ROW WHEN (NEW.status<>'open' OR NOT NEW.turbo_mode OR NEW.restricted_writes OR NEW.revision<>OLD.revision)
 EXECUTE FUNCTION public.expire_task_grants();
