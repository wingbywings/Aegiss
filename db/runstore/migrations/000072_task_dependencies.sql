-- Concrete, operator-selected versions. Agent reads alone never become dependencies.
ALTER TABLE public.explorations ADD COLUMN IF NOT EXISTS dependencies jsonb NOT NULL DEFAULT '[]'::jsonb
 CHECK (jsonb_typeof(dependencies)='array' AND jsonb_array_length(dependencies)<=16);
