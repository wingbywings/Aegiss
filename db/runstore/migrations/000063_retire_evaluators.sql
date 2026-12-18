-- Archive offline trials and candidate checks without changing completed receipts.
UPDATE public.experiment_trials
SET state='stopped', reason='verifier_retired', completed_at=clock_timestamp(), lease_until=NULL
WHERE state IN ('queued','evaluating');
UPDATE public.experiments SET stopped=true, revision=revision+1 WHERE NOT stopped;
UPDATE public.evolution_checks SET state='unavailable', lease_until=clock_timestamp() WHERE state='evaluating';
UPDATE public.evolution_settings SET enabled=false WHERE enabled;
UPDATE public.evolution_bindings SET revoked=true, revision=revision+1 WHERE NOT revoked;

-- Neither an incomplete check nor a lost write acknowledgement proves success.
UPDATE public.app_changes SET state='blocked' WHERE state IN ('selected','verifying');
UPDATE public.source_changes SET state='blocked',revision=revision+1,lease_until=NULL WHERE state IN ('draft','checking');
UPDATE public.git_direct_writes SET state=CASE WHEN state='dispatched' THEN 'unknown' ELSE 'revoked' END
WHERE state IN ('dispatched','prepared');

-- Stop scheduled legacy work and invalidate outstanding run leases. Retain the
-- definitions, files, receipts and event streams for inspection.
UPDATE public.objectives o SET state='blocked',reason='evaluator_retired',revision=revision+1
WHERE o.state IN ('active','paused','blocked') AND (
  (o.event_kind='file' AND o.event_source LIKE 'snapshot-local-file:%')
  OR EXISTS (SELECT 1 FROM public.task_revisions t WHERE (t.project_id,t.task_id,t.revision)=(o.project_id,o.task_id,o.task_revision)
             AND jsonb_typeof(t.definition->'app_target')='object')
  OR EXISTS (SELECT 1 FROM public.evolution_task_bindings b WHERE (b.project_id,b.task_id)=(o.project_id,o.task_id)));

WITH retired AS (
    UPDATE public.runs r SET state='cancelled',desired_state=NULL,plan_lease_until=NULL,
        revision=r.revision+1,last_seq=r.last_seq+1,generation=r.generation+1
    FROM public.task_revisions t
    WHERE (r.project_id,r.task_id,r.task_revision)=(t.project_id,t.task_id,t.revision)
      AND r.state NOT IN ('completed','partial','failed','cancelled')
      AND (jsonb_typeof(t.definition->'app_target')='object' OR EXISTS (
        SELECT 1 FROM public.evolution_task_bindings b WHERE (b.project_id,b.task_id)=(r.project_id,r.task_id)) OR EXISTS (
        SELECT 1 FROM public.evolution_binding_runs b WHERE (b.project_id,b.run_id)=(r.project_id,r.id)))
    RETURNING r.project_id,r.id,r.last_seq,r.revision
), attempts AS (
    UPDATE public.run_attempts a SET state=CASE WHEN effect='external' THEN 'unknown' ELSE 'interrupted' END
    FROM retired r WHERE (a.project_id,a.run_id)=(r.project_id,r.id) AND a.state='running'
), controls AS (
    UPDATE public.run_control_operations c SET state='revoked',revoked_at=clock_timestamp()
    FROM retired r WHERE (c.project_id,c.run_id)=(r.project_id,r.id) AND c.state IN ('pending','approved')
), events AS (
    INSERT INTO public.run_events(project_id,run_id,seq,revision,kind,payload)
    SELECT project_id,id,last_seq,revision,'run.cancelled','{"state":"cancelled","reason":"evaluator_retired"}' FROM retired
    RETURNING id
)
INSERT INTO public.outbox(event_id) SELECT id FROM events;
