-- Idempotent failed attempts, separated from the rolled back proof transaction.
CREATE TABLE IF NOT EXISTS public.exploration_proof_gaps (
 exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
 revision bigint NOT NULL,
 goal_id bigint NOT NULL REFERENCES public.exploration_nodes(id) ON DELETE CASCADE,
 call_id text NOT NULL,
 gap_key text NOT NULL,
 detail jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 resolved_at timestamptz,
 PRIMARY KEY(exploration_id,revision,goal_id,call_id)
);
CREATE INDEX IF NOT EXISTS current_proof_gaps ON public.exploration_proof_gaps(exploration_id,revision,goal_id,gap_key) WHERE resolved_at IS NULL;
