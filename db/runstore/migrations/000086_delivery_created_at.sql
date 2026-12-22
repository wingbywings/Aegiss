ALTER TABLE public.exploration_deliveries
    ADD COLUMN IF NOT EXISTS created_at timestamptz NOT NULL DEFAULT now();

UPDATE public.exploration_deliveries d
SET created_at = COALESCE(g.completed_at, f.created_at, g.updated_at, d.created_at)
FROM public.exploration_nodes g, public.exploration_nodes f
WHERE g.id = d.goal_id AND f.id = d.fact_id;
