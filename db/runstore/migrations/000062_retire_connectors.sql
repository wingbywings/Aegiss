-- Keep historical receipts, snapshots and backup table layouts. No retired
-- transport can take a new lease or dispatch an operation after this upgrade.
UPDATE public.runner_invites SET expires_at=clock_timestamp()
WHERE used_at IS NULL AND expires_at>clock_timestamp();
UPDATE public.managed_runners SET revoked_at=clock_timestamp() WHERE revoked_at IS NULL;
UPDATE public.managed_operations SET state='expired', request=NULL, lease_until=NULL
WHERE state IN ('queued','leased');
-- A lost device acknowledgement cannot safely be classified as success or failure.
UPDATE public.device_operations SET status='unknown' WHERE status='executing';
UPDATE public.device_operations SET expires_at=clock_timestamp()
WHERE status='prepared' AND expires_at>clock_timestamp();
