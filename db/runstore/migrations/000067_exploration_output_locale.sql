ALTER TABLE public.explorations
    ADD COLUMN IF NOT EXISTS output_locale text NOT NULL DEFAULT '';
