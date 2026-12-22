-- Keep the requested WebFetch URL so research can match frozen sources after redirects.
ALTER TABLE public.execution_receipts
    ADD COLUMN IF NOT EXISTS request_target text NOT NULL DEFAULT '';
