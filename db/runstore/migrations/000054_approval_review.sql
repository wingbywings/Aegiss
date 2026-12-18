-- Preserve the ordering of existing rules when switching to highest-first.
ALTER TABLE public.approval_rules
    ALTER COLUMN priority TYPE bigint USING (100::bigint - priority::bigint),
    ALTER COLUMN priority SET DEFAULT 0,
    ADD COLUMN match_type text NOT NULL DEFAULT 'legacy' CHECK (match_type IN ('legacy','regex','string')),
    ADD COLUMN tool_match text NOT NULL DEFAULT 'glob' CHECK (tool_match IN ('glob','regex','string')),
    ADD COLUMN message text NOT NULL DEFAULT '',
    ADD COLUMN timeout_enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN timeout_seconds integer NOT NULL DEFAULT 600 CHECK (timeout_seconds BETWEEN 1 AND 31536000),
    ADD COLUMN timeout_action text NOT NULL DEFAULT 'deny' CHECK (timeout_action IN ('deny','allow'));
-- Leave custom ordering intact. Restore the protection level of unedited
-- install defaults above rules created by the old fixed-priority Web form.
UPDATE public.approval_rules SET priority=CASE priority
    WHEN 95 THEN 100 WHEN 94 THEN 99 WHEN 90 THEN 95 WHEN 85 THEN 94 END
WHERE project_id IS NULL AND created_at=updated_at AND tool_pattern='Bash,shell_open,shell_send'
AND (name,priority,action) IN (
    ('[内置] 禁止递归强删根目录或上级路径',95,'deny'),
    ('[内置] 禁止直接覆写块设备或格式化磁盘 (dd/mkfs)',94,'deny'),
    ('[内置] 远程脚本管道直执行需审批 (curl/wget | sh)',90,'ask'),
    ('[内置] Git 强制推送需人工审批',85,'ask'));
DROP INDEX public.idx_approval_rules_proj;
CREATE INDEX idx_approval_rules_proj ON public.approval_rules(project_id,priority DESC,id);
ALTER TABLE public.approval_requests
    ADD COLUMN decision_source text NOT NULL DEFAULT 'manual',
    ADD COLUMN audit jsonb NOT NULL DEFAULT '{}';
UPDATE public.approval_requests SET decision_source='rule' WHERE decision_note='auto-denied by rule';
CREATE INDEX idx_approval_req_scope ON public.approval_requests(project_id,id DESC);
CREATE INDEX idx_approval_req_task ON public.approval_requests(exploration_id,id DESC);
