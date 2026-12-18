-- Keep approvals, inbox items and explorations created by earlier triggers.
DROP TABLE IF EXISTS public.notify_deliveries, public.notify_channels,
    public.channel_callbacks, public.channel_deliveries,
    public.trigger_history, public.task_triggers;
ALTER TABLE public.recovery_hold DROP COLUMN IF EXISTS outbound_floor;

-- An explicit empty list must still disable all tools after the upgrade.
UPDATE public.global_role_models
SET session_tools = session_tools - ARRAY['list_task_schedules', 'create_task_schedule', 'set_task_schedule_enabled'],
    tools_revision = tools_revision + 1
WHERE role_key = 'auto'
  AND session_tools ?| ARRAY['list_task_schedules', 'create_task_schedule', 'set_task_schedule_enabled'];
