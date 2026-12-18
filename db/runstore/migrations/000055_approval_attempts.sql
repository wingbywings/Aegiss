-- One row per reviewer attempt, independent of approval history retention.
CREATE TABLE public.approval_judge_attempts (
    review_id text NOT NULL,
    attempt integer NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    project_id bigint, exploration_id bigint, conversation_id bigint,
    reviewer text NOT NULL, model text NOT NULL, revision integer NOT NULL DEFAULT 0,
    status text NOT NULL CHECK (status IN ('ok','error','legacy')),
    failure text NOT NULL DEFAULT '', latency_ms bigint,
    input_tokens bigint NOT NULL, output_tokens bigint NOT NULL,
    cache_read bigint NOT NULL DEFAULT 0, cache_write bigint NOT NULL DEFAULT 0,
    request_digest text NOT NULL DEFAULT '',
    attempts integer NOT NULL DEFAULT 1,
    PRIMARY KEY(review_id, attempt)
);
CREATE INDEX approval_judge_time ON public.approval_judge_attempts(created_at);
CREATE INDEX approval_judge_reviewer ON public.approval_judge_attempts(reviewer,created_at);
-- Historical aggregates have no per-attempt timings or error classifications.
INSERT INTO public.approval_judge_attempts
(review_id,attempt,created_at,project_id,exploration_id,conversation_id,reviewer,model,revision,status,input_tokens,output_tokens,attempts)
SELECT 'legacy-'||id,1,created_at,project_id,exploration_id,conversation_id,
CASE WHEN audit ? 'jev_id' THEN 'jev:'||(audit->>'jev_id')
     WHEN audit ? 'profile_id' THEN 'profile:'||(audit->>'profile_id') ELSE 'legacy' END,
coalesce(audit->>'model_name',''),coalesce((audit->>'jev_revision')::int,0),'legacy',
coalesce((audit->>'input_tokens')::bigint,0),coalesce((audit->>'output_tokens')::bigint,0),coalesce((audit->>'attempts')::int,0)
FROM public.approval_requests WHERE audit->>'model_fallback'='true';
