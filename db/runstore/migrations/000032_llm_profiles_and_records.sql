CREATE TABLE public.system_settings (
    key text PRIMARY KEY,
    value text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE public.llm_profiles (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL UNIQUE,
    format text NOT NULL CHECK (format IN ('openai', 'anthropic', 'openai-responses', 'gemini')),
    base_url text,
    proxy text,
    model text NOT NULL,
    api_key text,
    api_key_hint text,
    rate_per_second double precision NOT NULL DEFAULT 0,
    rate_per_minute double precision NOT NULL DEFAULT 0,
    context_window_k integer NOT NULL DEFAULT 0,
    thinking_type text NOT NULL DEFAULT '',
    reasoning_effort text NOT NULL DEFAULT '',
    is_default boolean NOT NULL DEFAULT false,
    priority integer NOT NULL DEFAULT 0,
    pool_exclude boolean NOT NULL DEFAULT false,
    streaming boolean NOT NULL DEFAULT true,
    max_tokens integer NOT NULL DEFAULT 0,
    max_tokens_field text NOT NULL DEFAULT '',
    session_header_key text NOT NULL DEFAULT '',
    input_micros bigint NOT NULL DEFAULT 0 CHECK (input_micros >= 0),
    output_micros bigint NOT NULL DEFAULT 0 CHECK (output_micros >= 0),
    retry_connect_attempts integer NOT NULL DEFAULT 0 CHECK (retry_connect_attempts BETWEEN -1 AND 20),
    retry_connect_interval_ms integer NOT NULL DEFAULT 0 CHECK (retry_connect_interval_ms BETWEEN 0 AND 3600000),
    retry_empty_attempts integer NOT NULL DEFAULT 0 CHECK (retry_empty_attempts BETWEEN -1 AND 20),
    retry_empty_interval_ms integer NOT NULL DEFAULT 0 CHECK (retry_empty_interval_ms BETWEEN 0 AND 3600000),
    retry_stream_attempts integer NOT NULL DEFAULT 0 CHECK (retry_stream_attempts BETWEEN -1 AND 20),
    retry_stream_interval_ms integer NOT NULL DEFAULT 0 CHECK (retry_stream_interval_ms BETWEEN 0 AND 3600000),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX llm_profiles_single_default ON public.llm_profiles (is_default) WHERE is_default;

CREATE TABLE public.llm_profile_health (
    profile_id bigint PRIMARY KEY REFERENCES public.llm_profiles(id) ON DELETE CASCADE,
    fails integer NOT NULL DEFAULT 0,
    trips integer NOT NULL DEFAULT 0,
    open_until timestamptz,
    last_error text NOT NULL DEFAULT '',
    last_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE public.llm_records (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id bigint REFERENCES public.projects(id) ON DELETE CASCADE,
    run_id bigint,
    ts timestamptz NOT NULL DEFAULT now(),
    model text NOT NULL DEFAULT '',
    profile_name text,
    session_id text NOT NULL DEFAULT '',
    worker text,
    latency_ms integer NOT NULL DEFAULT 0,
    input_tokens integer NOT NULL DEFAULT 0,
    output_tokens integer NOT NULL DEFAULT 0,
    cache_read integer NOT NULL DEFAULT 0,
    cache_write integer NOT NULL DEFAULT 0,
    status text NOT NULL DEFAULT '',
    error text,
    request_body text,
    response_body text,
    raw_request text,
    raw_response text
);

CREATE INDEX idx_llm_records_ts ON public.llm_records (ts DESC, id DESC);
CREATE INDEX idx_llm_records_session ON public.llm_records (session_id);
CREATE INDEX idx_llm_records_project_run ON public.llm_records (project_id, run_id, id DESC);
