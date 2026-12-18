-- The upload is only a source for previously imported packages. New packages
-- live in the catalog itself and can be created before the first domain.
ALTER TABLE public.skill_reviews DROP COLUMN project_id,
    ADD PRIMARY KEY(skill_id,review_revision),
    ADD FOREIGN KEY(skill_id) REFERENCES public.skill_candidates(id);
ALTER TABLE public.skill_candidates DROP COLUMN project_id,
    DROP COLUMN visible_agents, DROP COLUMN visibility_revision,
    ADD FOREIGN KEY(upload_id) REFERENCES public.uploads(id),
    ADD COLUMN archive bytea CHECK (archive IS NULL OR (upload_id IS NULL AND octet_length(archive)<=4194304)),
    ADD COLUMN merged_into bigint REFERENCES public.skill_candidates(id);

-- Keep historical IDs and reviews. Show one copy of identical packages, and
-- require a new review if different enabled packages used the same name.
WITH packages AS (
    SELECT id,review_state,upload_id,
           max(manifest->>'name') FILTER (WHERE upload_id IS NULL) OVER (PARTITION BY archive_sha256) AS builtin,
           archive_sha256
    FROM public.skill_candidates
), copies AS (
    SELECT id,first_value(id) OVER (
        PARTITION BY coalesce('builtin:'||builtin,archive_sha256)
        ORDER BY (upload_id IS NULL) DESC,(review_state='enabled') DESC,id) AS canonical
    FROM packages
)
UPDATE public.skill_candidates c SET merged_into=copies.canonical
FROM copies WHERE c.id=copies.id AND c.id<>copies.canonical;
WITH conflicts AS (
    UPDATE public.skill_candidates SET review_state='revoked',review_revision=review_revision+1
    WHERE merged_into IS NULL AND review_state='enabled' AND manifest->>'name' IN (
        SELECT manifest->>'name' FROM public.skill_candidates WHERE merged_into IS NULL AND review_state='enabled'
        GROUP BY 1 HAVING count(*)>1)
    RETURNING id,review_revision,archive_sha256,review_state
)
INSERT INTO public.skill_reviews(skill_id,review_revision,archive_sha256,decision) SELECT * FROM conflicts;
CREATE UNIQUE INDEX global_skill_archive ON public.skill_candidates(archive_sha256) WHERE merged_into IS NULL;
CREATE UNIQUE INDEX one_enabled_skill_name ON public.skill_candidates((manifest->>'name'))
    WHERE merged_into IS NULL AND review_state='enabled';
CREATE UNIQUE INDEX one_builtin_skill_name ON public.skill_candidates((manifest->>'name'))
    WHERE merged_into IS NULL AND upload_id IS NULL AND archive IS NULL;

-- Skill is installed automatically only when the agent has a usable grant.
UPDATE public.global_role_models SET session_tools=session_tools-'Skill',tools_revision=tools_revision+1
WHERE session_tools ? 'Skill';
UPDATE public.projects p SET session_tools=(
    SELECT jsonb_object_agg(key,value-'Skill') FROM jsonb_each(p.session_tools)
), session_tools_revision=session_tools_revision+1
WHERE EXISTS (SELECT FROM jsonb_each(p.session_tools) WHERE value ? 'Skill');

-- No domain grant is implicitly promoted to a global grant.
ALTER TABLE public.global_role_models ADD COLUMN skill_revision integer NOT NULL DEFAULT 1;
ALTER TABLE public.chat_agents ADD COLUMN skill_revision integer NOT NULL DEFAULT 1;
CREATE TABLE public.skill_agent_bindings (
    skill_id bigint NOT NULL REFERENCES public.skill_candidates(id) ON DELETE CASCADE,
    project_id bigint,
    agent_key text NOT NULL,
    FOREIGN KEY(project_id,agent_key) REFERENCES public.chat_agents(project_id,agent_key) ON DELETE CASCADE,
    CHECK ((project_id IS NULL) = (agent_key IN ('mainagent','goals','planner','worker','auto','assistant'))),
    UNIQUE NULLS NOT DISTINCT (agent_key,project_id,skill_id)
);
