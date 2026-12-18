-- Run against v37 before upgrading. No connection strings, arguments or secrets.
BEGIN READ ONLY;
SELECT s.id AS service_id,s.name,p.id AS domain_id,p.name AS domain_name,p.kind,
       CASE WHEN s.project_id IS NULL THEN 'pending' ELSE 'retained' END AS migration,
       CASE WHEN s.visible_agents='[]' THEN (
         SELECT string_agg(role,',' ORDER BY role) FROM (
           SELECT unnest(ARRAY['assistant','mainagent','planner','worker']) AS role
           UNION SELECT agent_key FROM public.conversations WHERE project_id=s.project_id OR s.project_id IS NULL
         ) roles) ELSE s.visible_agents::text END AS roles,
       s.enabled,
       EXISTS(SELECT 1 FROM public.mcp_servers other WHERE other.id<>s.id
         AND other.name=s.name AND (other.project_id=p.id OR other.project_id IS NULL)) AS conflict,
       (SELECT string_agg(c.id::text,',' ORDER BY c.id) FROM public.skill_candidates c
        WHERE c.project_id=p.id AND EXISTS (
          SELECT 1 FROM jsonb_array_elements(c.manifest->'requires') req
          WHERE req->>'kind'='mcp' AND req->>'name'=s.name)) AS dependent_skill_ids
FROM public.mcp_servers s LEFT JOIN public.projects p ON s.project_id IS NULL OR p.id=s.project_id
ORDER BY s.id,p.id;
SELECT p.id,p.kind,count(e.id) AS tasks, '/tasks/?project='||p.id AS bookmark,
 'projects/'||p.id||'/workspace' AS materials
FROM public.projects p LEFT JOIN public.explorations e ON e.project_id=p.id GROUP BY p.id ORDER BY p.id;
ROLLBACK;
