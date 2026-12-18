-- Existing releases retain their runtime provenance. New approvals require protocol v2.
ALTER TABLE public.method_settings ADD COLUMN daily_micros bigint NOT NULL DEFAULT 1000000
 CHECK (daily_micros BETWEEN 0 AND 1000000000000);
ALTER TABLE public.method_checks
 ADD COLUMN pricing jsonb NOT NULL DEFAULT '{}',
 ADD COLUMN reserved_micros bigint NOT NULL DEFAULT 0 CHECK(reserved_micros>=0),
 ADD COLUMN used_micros bigint CHECK(used_micros>=0);

-- Derived, owner-only cache. No agent can fetch it. Refresh work is bounded
-- and runs entirely in a transaction, so a crash never loses the next scan.
CREATE TABLE public.method_extractions (
 project_id bigint PRIMARY KEY REFERENCES public.projects(id) ON DELETE CASCADE,
 revision integer NOT NULL,
 scanned_at timestamptz NOT NULL DEFAULT now(),
 scans bigint NOT NULL DEFAULT 1,
 changes bigint NOT NULL DEFAULT 1,
 elapsed_ms bigint NOT NULL,
 result jsonb NOT NULL
);
CREATE INDEX method_checks_by_time ON public.method_checks(project_id,created_at DESC);
CREATE INDEX method_usage_by_task ON public.method_events(project_id,owner,version_id);
CREATE INDEX method_sources_by_task ON public.method_sources(project_id,exploration_id);

-- A v40 tools cache did not fingerprint input schemas. Require fresh discovery
-- and a new version for those bindings, including any dependent templates.
CREATE OR REPLACE VIEW public.method_live AS
SELECT v.* FROM public.method_health v WHERE v.healthy
 AND (coalesce(v.body->>'service','')='' OR v.body->>'catalog_protocol'='2')
 AND (v.origin IS NULL OR EXISTS(
 SELECT 1 FROM public.method_health src WHERE src.id=v.origin AND src.state='released' AND src.healthy
 AND (src.origin IS NULL OR EXISTS (SELECT 1 FROM public.method_health parent WHERE parent.id=src.origin AND parent.state='released' AND parent.healthy))
 ));

-- Close the upgrade window for activity restored without a v40 snapshot.
INSERT INTO public.method_snapshots(project_id,owner,versions)
SELECT project_id,'task/'||id,'{}'::bigint[] FROM public.explorations e
 WHERE e.round_no>0 OR EXISTS(SELECT 1 FROM public.task_activities a WHERE a.exploration_id=e.id)
UNION ALL
SELECT project_id,'chat/'||id,'{}'::bigint[] FROM public.conversations c
 WHERE project_id IS NOT NULL AND EXISTS(SELECT 1 FROM public.conversation_activities a WHERE a.conversation_id=c.id)
ON CONFLICT DO NOTHING;
