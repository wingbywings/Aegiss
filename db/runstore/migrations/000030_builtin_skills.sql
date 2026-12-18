-- Built-in packages are read from the binary and never added to project files.
ALTER TABLE public.skill_candidates ALTER COLUMN upload_id DROP NOT NULL;
CREATE UNIQUE INDEX one_builtin_skill_name
    ON public.skill_candidates(project_id, (manifest->>'name'))
    WHERE upload_id IS NULL;
