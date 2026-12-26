-- Add per-task Turbo mode flag for autonomous authorized trading (tether-wdk, polymarket, kalshi).
ALTER TABLE public.explorations
    ADD COLUMN IF NOT EXISTS turbo_mode boolean NOT NULL DEFAULT false;
