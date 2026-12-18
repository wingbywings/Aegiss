-- Only previously recorded local errors have an unambiguous phase.
ALTER TABLE public.approval_judge_attempts
 ADD COLUMN phase text NOT NULL DEFAULT 'unknown'
 CHECK (phase IN ('unknown','local','provider','started','response'));
UPDATE public.approval_judge_attempts SET phase='local'
WHERE failure IN ('instance_unavailable','key_missing');
