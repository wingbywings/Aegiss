-- Opaque incident keys survive backup/restore. Existing receipts are deliberately
-- left unlinked: their timestamps cannot establish a common cancellation.
CREATE TABLE public.exploration_pauses (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
 revision bigint NOT NULL,
 started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 resumed_at timestamptz,
 root_attempt bigint,
 cause text NOT NULL,
 entered_from_open boolean NOT NULL,
 resources jsonb
);
CREATE UNIQUE INDEX current_exploration_pause ON public.exploration_pauses(exploration_id, revision) WHERE resumed_at IS NULL;
CREATE INDEX exploration_pause_history ON public.exploration_pauses(exploration_id,started_at DESC);
ALTER TABLE public.exploration_interrupts ADD COLUMN pause_id uuid;
ALTER TABLE public.exploration_attempts ADD COLUMN pause_id uuid;
CREATE INDEX pause_attempts ON public.exploration_attempts(pause_id) WHERE pause_id IS NOT NULL;
CREATE INDEX pause_events ON public.exploration_interrupts(pause_id) WHERE pause_id IS NOT NULL;

CREATE TABLE public.exploration_control_audit (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
 requested_at timestamptz NOT NULL,
 actor text NOT NULL,
 action text NOT NULL,
 intent_id bigint,
 attempt_id bigint,
 reason text,
 accepted boolean NOT NULL
);
CREATE INDEX control_by_task ON public.exploration_control_audit(exploration_id,requested_at);
