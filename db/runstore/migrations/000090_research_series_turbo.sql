-- Persist series-level Turbo mode so any continuous research series can toggle
-- autonomous authorized trading even after earlier periods are confirmed.
ALTER TABLE public.research_series
    ADD COLUMN IF NOT EXISTS turbo_mode boolean NOT NULL DEFAULT false;

UPDATE public.research_series s
SET turbo_mode = true
WHERE EXISTS (
    SELECT 1
    FROM public.research_periods p
    WHERE p.series_id = s.id
      AND coalesce((p.frozen_input->'scope'->>'turbo_mode')::boolean, false) = true
);
