-- All model-triggering paths are opt-in, independently of recall and extraction.
CREATE TABLE public.knowledge_audit_settings (
    project_id bigint PRIMARY KEY REFERENCES public.projects(id) ON DELETE CASCADE,
    revision integer NOT NULL DEFAULT 1,
    on_change boolean NOT NULL DEFAULT false,
    manual boolean NOT NULL DEFAULT false,
    daily_at timestamptz,
    weekly_at timestamptz,
    scan_hour integer NOT NULL CHECK (scan_hour BETWEEN 0 AND 23),
    week_day integer NOT NULL CHECK (week_day BETWEEN 0 AND 6),
    daily_limit integer NOT NULL CHECK (daily_limit BETWEEN 1 AND 10000),
    token_limit integer NOT NULL DEFAULT 0 CHECK (token_limit BETWEEN 0 AND 1000000000),
    estimated_tokens bigint NOT NULL DEFAULT 0,
    daily_cursor bigint NOT NULL DEFAULT 0,
    usage_date date,
    calls integer NOT NULL DEFAULT 0
);
CREATE TABLE public.knowledge_audit_runs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.knowledge_audit_settings(project_id) ON DELETE CASCADE,
    origin text NOT NULL CHECK (origin IN ('change','manual','daily','weekly')),
    target bigint,
    lower_id bigint NOT NULL DEFAULT 0,
    upper_id bigint NOT NULL,
    cursor_hi bigint NOT NULL DEFAULT 0,
    cursor_lo bigint NOT NULL DEFAULT 0,
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','running','done','cancelled','failed')),
    attempts integer NOT NULL DEFAULT 0,
    lease uuid,
    ready_at timestamptz NOT NULL DEFAULT now(),
    compared integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY(project_id,target) REFERENCES public.knowledge_versions(project_id,id)
);
CREATE UNIQUE INDEX knowledge_audit_pending ON public.knowledge_audit_runs(project_id,origin,coalesce(target,0))
    WHERE state IN ('queued','running');
CREATE INDEX knowledge_audit_ready ON public.knowledge_audit_runs(ready_at,id) WHERE state IN ('queued','running');
CREATE INDEX knowledge_audit_history ON public.knowledge_audit_runs(project_id,id DESC);

-- Immutable version pairs double as a comparison cache. Keep reviewer decisions
-- on the exact pair, so revisions can be assessed independently.
CREATE TABLE public.knowledge_audit_pairs (
    project_id bigint NOT NULL,
    hi bigint NOT NULL,
    lo bigint NOT NULL CHECK (lo < hi),
    kind text NOT NULL CHECK (kind IN ('conflict','duplicate','scope','evolution','none')),
    reason text NOT NULL,
    suggestion text NOT NULL,
    confidence integer NOT NULL CHECK (confidence BETWEEN 0 AND 100),
    checked_at timestamptz NOT NULL DEFAULT now(),
    dismissed_at timestamptz,
    PRIMARY KEY(project_id,hi,lo),
    FOREIGN KEY(project_id,hi) REFERENCES public.knowledge_versions(project_id,id) ON DELETE CASCADE,
    FOREIGN KEY(project_id,lo) REFERENCES public.knowledge_versions(project_id,id) ON DELETE CASCADE
);
CREATE INDEX knowledge_audit_review ON public.knowledge_audit_pairs(project_id,checked_at DESC)
    WHERE kind <> 'none' AND dismissed_at IS NULL;
