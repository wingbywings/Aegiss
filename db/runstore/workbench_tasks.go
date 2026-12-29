package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// WorkbenchTask is a project-scoped view of existing execution records.
// Its key includes the source namespace because the identity sequences overlap.
type WorkbenchTask struct {
	Key             string              `json:"key"`
	ProjectID       int64               `json:"project_id"`
	Kind            string              `json:"kind"`
	Title           string              `json:"title"`
	LatestExecution *WorkbenchExecution `json:"latest_execution"`
	ExecutionCount  int                 `json:"execution_count"`
	Triggers        []WorkbenchTrigger  `json:"triggers"`
	CreatedAt       time.Time           `json:"created_at"`
}

type WorkbenchExecution struct {
	Key              string      `json:"key"`
	TaskKey          string      `json:"task_key"`
	ExplorationID    *int64      `json:"exploration_id,omitempty"`
	PeriodID         *int64      `json:"period_id,omitempty"`
	Ordinal          int         `json:"ordinal"`
	Status           string      `json:"status"`
	Revision         int64       `json:"revision"`
	SourceVersionID  *int64      `json:"source_version_id,omitempty"`
	StartedAt        time.Time   `json:"started_at"`
	Acceptance       string      `json:"acceptance"`
	AcceptanceConfig *Acceptance `json:"acceptance_config,omitempty"`
	Summary          string      `json:"summary"`
	TurboMode        bool        `json:"turbo_mode"`
	RestrictedWrites bool        `json:"restricted_writes"`
}

type WorkbenchTrigger struct {
	Key      string     `json:"key"`
	Type     string     `json:"type"`
	Enabled  bool       `json:"enabled"`
	Revision int64      `json:"revision"`
	NextAt   *time.Time `json:"next_at,omitempty"`
}

// Keep task and execution identities in one statement so converting or removing
// an exploration cannot cause it to appear twice between separate reads.
// The period owns the history even after exploration cleanup. Its frozen policy
// takes precedence over today's series settings when there is no live task.
const workbenchProjection = `
WITH tasks AS (
 SELECT 'react:'||e.id AS key,e.project_id,'react' AS kind,
        coalesce(nullif(btrim(e.description),''),e.goal) AS title,e.created_at,
        e.id AS exploration_id,NULL::bigint AS series_id
 FROM public.explorations e
 WHERE e.project_id=$1 AND ($2='' OR $2='react:'||e.id)
   AND NOT EXISTS (SELECT 1 FROM public.research_fires f
                   WHERE f.exploration_id=e.id AND f.trigger_id IS NOT NULL)
   AND NOT EXISTS (SELECT 1 FROM public.research_periods p
                   WHERE p.project_id=e.project_id AND p.exploration_id=e.id)
 UNION ALL
 SELECT 'research:'||s.id,s.project_id,'research',s.title,s.created_at,NULL::bigint,s.id
 FROM public.research_series s
 WHERE s.project_id=$1 AND ($2='' OR $2='research:'||s.id)
), executions AS (
 SELECT t.key AS task_key,'exp:'||e.id AS key,e.id AS exploration_id,NULL::bigint AS period_id,
        1 AS ordinal,e.status,e.revision,NULL::bigint AS source_version_id,
        e.created_at AS started_at,'' AS acceptance,e.summary,e.turbo_mode,e.restricted_writes
 FROM tasks t JOIN public.explorations e ON e.project_id=t.project_id AND e.id=t.exploration_id
 UNION ALL
 SELECT t.key,coalesce('exp:'||e.id,'fire:'||f.id),e.id,NULL::bigint,
        1+row_number() OVER(PARTITION BY t.key ORDER BY f.id),
        coalesce(e.status,'archived'),coalesce(e.revision,0),NULL::bigint,
        coalesce(e.created_at,f.created_at),'',coalesce(e.summary,''),
        coalesce(e.turbo_mode,(f.frozen_input->>'turbo_mode')::boolean,false),coalesce(e.restricted_writes,(f.frozen_input->>'restricted_writes')::boolean,false)
 FROM tasks t JOIN public.workbench_triggers g ON g.project_id=t.project_id AND g.root_id=t.exploration_id
 JOIN public.research_fires f ON f.project_id=g.project_id AND f.trigger_id=g.id AND f.state='started'
 LEFT JOIN public.explorations e ON e.project_id=f.project_id AND e.id=f.exploration_id
 UNION ALL
 SELECT t.key,'period:'||p.id,p.exploration_id,p.id,p.period_no,
        coalesce(e.status,p.status),coalesce(e.revision,v.revision,0),p.source_version_id,
        coalesce(e.created_at,p.created_at),coalesce(v.status,''),coalesce(e.summary,''),
        coalesce(e.turbo_mode,p.frozen_input#>>'{scope,turbo_mode}'='true',false),
        coalesce(e.restricted_writes,false)
 FROM tasks t JOIN public.research_periods p ON p.project_id=t.project_id AND p.series_id=t.series_id
 LEFT JOIN public.explorations e ON e.project_id=p.project_id AND e.id=p.exploration_id
 LEFT JOIN LATERAL (
    SELECT rv.status,rv.revision FROM public.research_versions rv
    WHERE rv.project_id=p.project_id AND rv.series_id=p.series_id AND rv.period_id=p.id
    ORDER BY rv.id DESC LIMIT 1
 ) v ON true
)`

// Read only operator-provided checks for the current revision. Do not surface
// arbitrary node payloads, frozen research input or plan configuration.
const workbenchExecutionJSON = `CASE WHEN x.key IS NOT NULL THEN
 to_jsonb(x) || jsonb_build_object('acceptance_config',
   (SELECT n.payload->'acceptance' FROM public.exploration_nodes n
    WHERE x.period_id IS NULL AND n.exploration_id=x.exploration_id AND n.revision=x.revision
      AND n.kind='goal' AND n.origin='user' AND n.payload @> '{"root_requirement":true}'::jsonb
    ORDER BY n.id DESC LIMIT 1))
 END`

func (s *AegissStore) WorkbenchTasks(ctx context.Context, project int64) ([]WorkbenchTask, error) {
	return s.workbenchTasks(ctx, project, "")
}

func (s *AegissStore) WorkbenchTask(ctx context.Context, project int64, key string) (WorkbenchTask, error) {
	if key == "" {
		return WorkbenchTask{}, sql.ErrNoRows
	}
	list, err := s.workbenchTasks(ctx, project, key)
	if err != nil {
		return WorkbenchTask{}, err
	}
	if len(list) == 0 {
		return WorkbenchTask{}, sql.ErrNoRows
	}
	return list[0], nil
}

func (s *AegissStore) workbenchTasks(ctx context.Context, project int64, key string) ([]WorkbenchTask, error) {
	rows, err := s.pool.QueryContext(ctx, workbenchProjection+`,
 ranked AS (
   SELECT e.*,count(*) OVER (PARTITION BY task_key) AS total,
          row_number() OVER (PARTITION BY task_key ORDER BY ordinal DESC) AS rank
   FROM executions e
 )
 SELECT t.key,t.project_id,t.kind,t.title,t.created_at,coalesce(x.total,0),
        coalesce((SELECT jsonb_agg(jsonb_build_object('key','plan:'||p.id,'type','schedule',
             'enabled',p.enabled,'revision',p.revision,'next_at',p.next_slot) ORDER BY p.id)
          FROM public.research_plans p WHERE p.project_id=t.project_id AND p.series_id=t.series_id),'[]'::jsonb) ||
        coalesce((SELECT jsonb_agg(jsonb_build_object('key','trigger:'||g.id,'type',g.kind,
             'enabled',g.enabled,'revision',g.revision,'next_at',g.next_slot) ORDER BY g.id)
          FROM public.workbench_triggers g WHERE g.project_id=t.project_id AND g.root_id=t.exploration_id),'[]'::jsonb),
        `+workbenchExecutionJSON+`
 FROM tasks t LEFT JOIN ranked x ON x.task_key=t.key AND x.rank=1
 ORDER BY coalesce(x.started_at,t.created_at) DESC,t.key`, project, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkbenchTask{}
	for rows.Next() {
		var item WorkbenchTask
		var plans, latest []byte
		if err = rows.Scan(&item.Key, &item.ProjectID, &item.Kind, &item.Title, &item.CreatedAt, &item.ExecutionCount, &plans, &latest); err != nil {
			return nil, err
		}
		if len(latest) > 0 {
			if err = json.Unmarshal(latest, &item.LatestExecution); err != nil {
				return nil, err
			}
		}
		var scheduled []WorkbenchTrigger
		if err = json.Unmarshal(plans, &scheduled); err != nil {
			return nil, err
		}
		item.Triggers = []WorkbenchTrigger{{Key: "manual:" + item.Key, Type: "manual", Enabled: true, Revision: 1}}
		for _, trigger := range scheduled {
			if trigger.Type == "manual" {
				item.Triggers[0] = trigger
			} else {
				item.Triggers = append(item.Triggers, trigger)
			}
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *AegissStore) WorkbenchExecutions(ctx context.Context, project int64, key string) ([]WorkbenchExecution, error) {
	if key == "" {
		return nil, sql.ErrNoRows
	}
	rows, err := s.pool.QueryContext(ctx, workbenchProjection+`
 SELECT t.key,`+workbenchExecutionJSON+` FROM tasks t LEFT JOIN executions x ON x.task_key=t.key
 ORDER BY x.ordinal DESC`, project, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkbenchExecution{}
	found := false
	for rows.Next() {
		var taskKey string
		var data []byte
		if err = rows.Scan(&taskKey, &data); err != nil {
			return nil, err
		}
		found = true
		if len(data) == 0 {
			continue
		}
		var e WorkbenchExecution
		if err = json.Unmarshal(data, &e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if !found {
		return nil, sql.ErrNoRows
	}
	return out, nil
}
