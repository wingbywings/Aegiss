-- Only transitions observed by this build enter the queue. Never replay
-- historical unknown receipts, and never mutate their outcome on review.
CREATE TABLE IF NOT EXISTS public.exploration_interrupts (
 exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
 revision bigint NOT NULL,
 kind text NOT NULL CHECK(kind IN ('inspect','pause','approval')),
 event_id bigint NOT NULL,
 attempt_id bigint NOT NULL DEFAULT 0,
 activity_id bigint,
 resolution text NOT NULL DEFAULT '',
 resolved_at timestamptz,
 PRIMARY KEY(exploration_id,revision,kind,event_id)
);
CREATE INDEX IF NOT EXISTS interrupt_pending ON public.exploration_interrupts(exploration_id,revision,kind,attempt_id) WHERE activity_id IS NULL AND resolved_at IS NULL;
