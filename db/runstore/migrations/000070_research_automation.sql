-- ReAct task IDs are independent of ProjectRun objectives and inbox events.
CREATE TABLE IF NOT EXISTS public.research_plans (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 project_id bigint NOT NULL,
 series_id bigint NOT NULL,
 revision bigint NOT NULL DEFAULT 1,
 config jsonb NOT NULL,
 enabled boolean NOT NULL DEFAULT false,
 next_slot timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(project_id,id),
 FOREIGN KEY(project_id,series_id) REFERENCES public.research_series(project_id,id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS research_plans_due ON public.research_plans(next_slot) WHERE enabled;

CREATE TABLE IF NOT EXISTS public.research_fires (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 project_id bigint NOT NULL,
 plan_id bigint NOT NULL,
 plan_revision bigint NOT NULL,
 config jsonb NOT NULL,
 slot timestamptz,
 event_key text NOT NULL,
 state text NOT NULL CHECK(state IN ('waiting','merged','skipped','started')),
 reason text NOT NULL,
 exploration_id bigint UNIQUE REFERENCES public.explorations(id) ON DELETE SET NULL,
 period_id bigint,
 source_version_id bigint,
 baseline_at_start bigint,
 result_version_id bigint,
 deadline_unix bigint,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(project_id,id),
 UNIQUE(plan_id,slot),
 UNIQUE(plan_id,event_key),
 FOREIGN KEY(project_id,plan_id) REFERENCES public.research_plans(project_id,id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS research_fires_waiting ON public.research_fires(plan_id) WHERE state='waiting';
CREATE INDEX IF NOT EXISTS research_fires_project ON public.research_fires(project_id,id DESC);

CREATE TABLE IF NOT EXISTS public.research_call_charges (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 project_id bigint NOT NULL,
 fire_id bigint NOT NULL,
 model text NOT NULL,
 final_round boolean NOT NULL,
 state text NOT NULL CHECK(state IN ('reserved','settled','unknown')),
 input_tokens bigint NOT NULL CHECK(input_tokens>=0),
 output_tokens bigint NOT NULL CHECK(output_tokens>=0),
 cost_micros bigint,
 pricing jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 finished_at timestamptz,
 FOREIGN KEY(project_id,fire_id) REFERENCES public.research_fires(project_id,id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS research_charges_fire ON public.research_call_charges(fire_id);

CREATE TABLE IF NOT EXISTS public.research_inbox (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 project_id bigint NOT NULL,
 fire_id bigint NOT NULL,
 category text NOT NULL CHECK(category IN ('approval','missing','budget','change','summary')),
 event_key text NOT NULL,
 detail text NOT NULL,
 read_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(fire_id,event_key),
 FOREIGN KEY(project_id,fire_id) REFERENCES public.research_fires(project_id,id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS research_inbox_project ON public.research_inbox(project_id,id DESC);

CREATE OR REPLACE FUNCTION public.research_approval_notice() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status='pending' THEN
  INSERT INTO public.research_inbox(project_id,fire_id,category,event_key,detail)
  SELECT f.project_id,f.id,'approval','tool:'||NEW.id,'tool_approval'
  FROM public.research_fires f WHERE f.exploration_id=NEW.exploration_id
  ON CONFLICT DO NOTHING;
 ELSE
  UPDATE public.research_inbox i SET read_at=coalesce(i.read_at,now()) FROM public.research_fires f
  WHERE f.exploration_id=NEW.exploration_id AND i.fire_id=f.id AND i.event_key='tool:'||NEW.id;
 END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS research_approval_notice ON public.approval_requests;
CREATE TRIGGER research_approval_notice AFTER INSERT OR UPDATE OF status ON public.approval_requests
 FOR EACH ROW WHEN (NEW.exploration_id IS NOT NULL) EXECUTE FUNCTION public.research_approval_notice();

CREATE OR REPLACE FUNCTION public.research_gap_notice() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO public.research_inbox(project_id,fire_id,category,event_key,detail)
 SELECT f.project_id,f.id,'missing','version:'||NEW.id,'evidence_incomplete'
 FROM public.research_fires f WHERE f.exploration_id=NEW.exploration_id ON CONFLICT DO NOTHING;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS research_gap_notice ON public.research_versions;
CREATE TRIGGER research_gap_notice AFTER INSERT ON public.research_versions
 FOR EACH ROW WHEN (NEW.status='draft') EXECUTE FUNCTION public.research_gap_notice();
