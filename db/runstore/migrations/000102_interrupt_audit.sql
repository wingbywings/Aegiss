-- A tool observation is audit data only. It never substitutes for a final receipt.
ALTER TABLE public.execution_receipts ADD COLUMN IF NOT EXISTS observation jsonb;
ALTER TABLE public.exploration_attempts ADD COLUMN IF NOT EXISTS interrupt_cause text;
ALTER TABLE public.exploration_interrupts
    ADD COLUMN IF NOT EXISTS queued_at timestamptz,
    ADD COLUMN IF NOT EXISTS resumed_at timestamptz;

-- Older releases used resolution for acknowledging a pause, not checking results.
UPDATE public.exploration_interrupts
SET resumed_at=resolved_at, resolution='', resolved_at=NULL
WHERE resolution='operator_resumed' AND kind IN ('pause','approval') AND resolved_at IS NOT NULL;

ALTER TABLE public.task_activities ADD COLUMN IF NOT EXISTS notice_version integer NOT NULL DEFAULT 0;
