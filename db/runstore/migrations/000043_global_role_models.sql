CREATE TABLE public.global_role_models (
    role_key text PRIMARY KEY CHECK (role_key IN ('main','planner','worker')),
    version integer NOT NULL DEFAULT 1 CHECK (version > 0),
    model text NOT NULL DEFAULT '',
    model_locked boolean NOT NULL DEFAULT false CHECK (NOT model_locked OR model <> '')
);

-- Preserve an unambiguous explicit choice. Never pick a winning domain or
-- promote a worker slot override. Historical agent_versions stay intact.
INSERT INTO public.global_role_models(role_key, model, model_locked)
SELECT keys.role_key, coalesce(bindings.model,''), coalesce(bindings.locked,false)
FROM (VALUES ('main'),('planner'),('worker')) AS keys(role_key)
LEFT JOIN (
    SELECT v.role_key, min(v.model) AS model, bool_and(v.model_locked) AS locked
    FROM public.agent_roles r JOIN public.agent_versions v
      ON (v.project_id,v.role_key,v.version)=(r.project_id,r.role_key,r.current_version)
    WHERE v.model <> '' AND v.role_key=v.kind
    GROUP BY v.role_key
    HAVING count(DISTINCT (v.model,v.model_locked))=1
) bindings USING(role_key);
