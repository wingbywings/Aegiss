-- Keep rule IDs for audit history. Never promote a domain's automatic grants.
UPDATE public.approval_rules
SET enabled = enabled AND action <> 'allow',
    timeout_action = CASE WHEN action = 'ask' THEN 'deny' ELSE timeout_action END,
    updated_at = now()
WHERE project_id IS NOT NULL;

ALTER TABLE public.approval_rules DROP COLUMN project_id;
CREATE INDEX idx_approval_rules_priority ON public.approval_rules(priority DESC, id);
