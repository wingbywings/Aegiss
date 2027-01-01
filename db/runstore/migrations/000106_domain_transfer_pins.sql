-- User-selected relative paths only. No file data or transfer secrets.
ALTER TABLE public.projects ADD COLUMN transfer_pins jsonb NOT NULL DEFAULT '[]'
    CHECK (jsonb_typeof(transfer_pins)='array' AND jsonb_array_length(transfer_pins)<=4096);
