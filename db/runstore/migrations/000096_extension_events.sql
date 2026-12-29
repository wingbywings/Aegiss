CREATE TABLE public.domain_extensions (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 project_id bigint NOT NULL REFERENCES public.projects(id) ON DELETE CASCADE,
 name text NOT NULL,
 topic text NOT NULL,
 enabled boolean NOT NULL DEFAULT true,
 revision bigint NOT NULL DEFAULT 1,
 token_hash bytea,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE (project_id,id),
 UNIQUE (project_id,name),
 CHECK (enabled=(token_hash IS NOT NULL) AND (token_hash IS NULL OR octet_length(token_hash)=32))
);
CREATE TABLE public.extension_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 project_id bigint NOT NULL,
 extension_id bigint NOT NULL,
 extension_revision bigint NOT NULL,
 event_key text NOT NULL,
 topic text NOT NULL,
 observed_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL,
 payload jsonb NOT NULL CHECK (jsonb_typeof(payload)='object'),
 digest text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(project_id,id),
 UNIQUE(extension_id,event_key),
 FOREIGN KEY(project_id,extension_id) REFERENCES public.domain_extensions(project_id,id) ON DELETE CASCADE,
 CHECK(expires_at>observed_at)
);
CREATE INDEX extension_events_recent ON public.extension_events(extension_id,created_at DESC);
ALTER TABLE public.research_fires ADD COLUMN extension_event_id bigint,
 ADD FOREIGN KEY(project_id,extension_event_id) REFERENCES public.extension_events(project_id,id) ON DELETE CASCADE;
CREATE INDEX extension_fires_waiting ON public.research_fires(project_id,id) WHERE extension_event_id IS NOT NULL AND state='waiting';
