-- No backfill. Earlier revisions keep their original evidence contracts.
CREATE TABLE IF NOT EXISTS public.exploration_requirements (
 exploration_id bigint NOT NULL REFERENCES public.explorations(id) ON DELETE CASCADE,
 revision bigint NOT NULL,
 goal_id bigint NOT NULL DEFAULT 0,
 rule_version integer NOT NULL,
 request_digest text NOT NULL,
 requirements jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(exploration_id,revision,goal_id)
);
