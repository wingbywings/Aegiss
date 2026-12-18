-- Drop only the domain method subsystem. Knowledge, skills and MCP bindings
-- are independent resources and must survive the upgrade.
DROP VIEW IF EXISTS public.method_live, public.method_health, public.method_proofs;
DROP TABLE IF EXISTS public.method_events, public.method_snapshots, public.method_checks,
    public.method_sources, public.method_heads, public.method_versions,
    public.method_extractions, public.method_settings;
