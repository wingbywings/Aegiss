CREATE TABLE public.approval_rules (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint REFERENCES public.projects(id) ON DELETE CASCADE,
    name text NOT NULL,
    tool_pattern text NOT NULL DEFAULT '*',
    arg_pattern text NOT NULL DEFAULT '',
    action text NOT NULL DEFAULT 'ask' CHECK (action IN ('ask', 'allow', 'deny')),
    enabled boolean NOT NULL DEFAULT true,
    priority integer NOT NULL DEFAULT 100,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_approval_rules_proj ON public.approval_rules (project_id, priority ASC, id ASC);

CREATE TABLE public.approval_requests (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint REFERENCES public.projects(id) ON DELETE CASCADE,
    exploration_id bigint REFERENCES public.explorations(id) ON DELETE CASCADE,
    conversation_id bigint REFERENCES public.conversations(id) ON DELETE CASCADE,
    intent_id bigint REFERENCES public.exploration_nodes(id) ON DELETE SET NULL,
    worker text NOT NULL DEFAULT '',
    tool text NOT NULL,
    input jsonb NOT NULL DEFAULT '{}',
    rule_id bigint REFERENCES public.approval_rules(id) ON DELETE SET NULL,
    reason text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'denied', 'expired')),
    decision_note text NOT NULL DEFAULT '',
    decided_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_approval_req_status ON public.approval_requests (status, id DESC);

CREATE TABLE public.notify_channels (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint REFERENCES public.projects(id) ON DELETE CASCADE,
    name text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('webhook', 'dingtalk', 'feishu', 'wecom', 'telegram', 'email', 'slack', 'discord')),
    config jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(config) = 'object'),
    events jsonb NOT NULL DEFAULT '["exploration.achieved","exploration.failed","approval.pending"]' CHECK (jsonb_typeof(events) = 'array'),
    enabled boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE public.notify_deliveries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    channel_id bigint NOT NULL REFERENCES public.notify_channels(id) ON DELETE CASCADE,
    event text NOT NULL,
    payload jsonb NOT NULL DEFAULT '{}',
    ok boolean NOT NULL DEFAULT false,
    status_code integer NOT NULL DEFAULT 0,
    error text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_notify_deliveries_ch ON public.notify_deliveries (channel_id, id DESC);

CREATE TABLE public.task_triggers (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
    name text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('cron', 'interval', 'event')),
    cron_expr text NOT NULL DEFAULT '',
    interval_seconds integer NOT NULL DEFAULT 0 CHECK (interval_seconds >= 0),
    event_type text NOT NULL DEFAULT '',
    goal text NOT NULL,
    description text NOT NULL DEFAULT '',
    enabled boolean NOT NULL DEFAULT true,
    last_fired_at timestamptz,
    next_run_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_task_triggers_next ON public.task_triggers (enabled, kind, next_run_at);

CREATE TABLE public.trigger_history (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    trigger_id bigint NOT NULL REFERENCES public.task_triggers(id) ON DELETE CASCADE,
    exploration_id bigint REFERENCES public.explorations(id) ON DELETE SET NULL,
    status text NOT NULL DEFAULT 'fired',
    message text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_trigger_history_trig ON public.trigger_history (trigger_id, id DESC);
