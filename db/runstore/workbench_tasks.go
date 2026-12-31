package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// WorkbenchTask is a project-scoped view of a unified task and its execution history.
// Keys use the "react:<root_id>" namespace for backward compatibility with existing URLs/APIs.
type WorkbenchTask struct {
	Key             string              `json:"key"`
	ProjectID       int64               `json:"project_id"`
	Kind            string              `json:"kind"`
	Title           string              `json:"title"`
	LatestExecution *WorkbenchExecution `json:"latest_execution"`
	ExecutionCount  int                 `json:"execution_count"`
	Triggers        []WorkbenchTrigger  `json:"triggers"`
	CreatedAt       time.Time           `json:"created_at"`
	WorkspaceBytes  *int64              `json:"workspace_bytes,omitempty"`
}

type WorkbenchExecution struct {
	Key              string       `json:"key"`
	TaskKey          string       `json:"task_key"`
	ExplorationID    *int64       `json:"exploration_id,omitempty"`
	PeriodID         *int64       `json:"period_id,omitempty"`
	Ordinal          int          `json:"ordinal"`
	Status           string       `json:"status"`
	Revision         int64        `json:"revision"`
	SourceVersionID  *int64       `json:"source_version_id,omitempty"`
	StartedAt        time.Time    `json:"started_at"`
	Acceptance       string       `json:"acceptance"`
	AcceptanceConfig *Acceptance  `json:"acceptance_config,omitempty"`
	Summary          string       `json:"summary"`
	Handoff          *TaskHandoff `json:"handoff,omitempty"`
	TriggerReason    string       `json:"trigger_reason,omitempty"`
	TurboMode        bool         `json:"turbo_mode"`
	RestrictedWrites bool         `json:"restricted_writes"`
	WorkspaceBytes   *int64       `json:"workspace_bytes,omitempty"`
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
const workbenchProjection = `
WITH tasks AS (
 SELECT 'react:'||e.id AS key,e.project_id,'react' AS kind,
        coalesce(nullif(btrim(e.description),''),e.goal) AS title,e.created_at,
        e.id AS exploration_id
 FROM public.explorations e
 WHERE e.project_id=$1 AND ($2='' OR $2='react:'||e.id)
   AND NOT EXISTS (SELECT 1 FROM public.research_fires f
                   WHERE f.exploration_id=e.id AND NOT f.in_place)
), raw_executions AS (
 SELECT t.key AS task_key,'exp:'||r.exploration_id||':r'||r.revision AS key,
        r.exploration_id,NULL::bigint AS period_id,
        coalesce(nullif(r.status,''),'archived') AS status,r.revision,NULL::bigint AS source_version_id,
        coalesce(r.started_at, CASE WHEN r.revision=1 THEN e.created_at ELSE r.created_at END) AS started_at,'' AS acceptance,
        coalesce(r.summary,'') AS summary,r.handoff,coalesce(r.trigger_reason,'') AS trigger_reason,
        coalesce((f.frozen_input->>'turbo_mode')::boolean,e.turbo_mode) AS turbo_mode,
        e.restricted_writes,
        coalesce(r.run_fire_id,0) AS sort_fire_id
 FROM tasks t
 JOIN public.explorations e ON e.project_id=t.project_id AND e.id=t.exploration_id
 JOIN public.exploration_revisions r ON r.exploration_id=e.id AND r.revision<e.revision AND r.run_archived
 LEFT JOIN public.research_fires f ON f.id=r.run_fire_id
 UNION ALL
 SELECT t.key AS task_key,
        CASE WHEN f.id IS NULL AND NOT EXISTS (
          SELECT 1 FROM public.exploration_revisions r WHERE r.exploration_id=e.id AND r.revision<e.revision AND r.run_archived
        ) THEN 'exp:'||e.id ELSE 'exp:'||e.id||':r'||e.revision END AS key,
        e.id AS exploration_id,NULL::bigint AS period_id,
        e.status,e.revision,NULL::bigint AS source_version_id,
        coalesce(f.created_at,e.created_at) AS started_at,'' AS acceptance,
        e.summary,e.handoff,coalesce(f.reason,'') AS trigger_reason,
        e.turbo_mode,e.restricted_writes,
        coalesce(f.id,0) AS sort_fire_id
 FROM tasks t
 JOIN public.explorations e ON e.project_id=t.project_id AND e.id=t.exploration_id
 LEFT JOIN public.research_fires f ON f.project_id=e.project_id AND f.exploration_id=e.id
   AND f.in_place AND f.exploration_revision=e.revision AND f.state='started'
 UNION ALL
 SELECT t.key,coalesce('exp:'||e.id,'fire:'||f.id),e.id,NULL::bigint,
        coalesce(e.status,'archived'),coalesce(e.revision,0),NULL::bigint,
        coalesce(e.created_at,f.created_at),'',coalesce(e.summary,''),e.handoff,f.reason,
        coalesce(e.turbo_mode,(f.frozen_input->>'turbo_mode')::boolean,false),
        coalesce(e.restricted_writes,(f.frozen_input->>'restricted_writes')::boolean,false),
        f.id AS sort_fire_id
 FROM tasks t JOIN public.workbench_triggers g ON g.project_id=t.project_id AND g.root_id=t.exploration_id
 JOIN public.research_fires f ON f.project_id=g.project_id AND f.trigger_id=g.id AND f.state='started' AND NOT f.in_place
 JOIN public.explorations e ON e.project_id=f.project_id AND e.id=f.exploration_id
), executions AS (
 SELECT task_key,key,exploration_id,period_id,
        row_number() OVER (PARTITION BY task_key ORDER BY started_at ASC, sort_fire_id ASC, revision ASC)::int AS ordinal,
        status,revision,source_version_id,started_at,acceptance,summary,handoff,trigger_reason,turbo_mode,restricted_writes
 FROM raw_executions
)`

// Read only operator-provided checks for the current revision.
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
		var triggersRaw, latest []byte
		if err = rows.Scan(&item.Key, &item.ProjectID, &item.Kind, &item.Title, &item.CreatedAt, &item.ExecutionCount, &triggersRaw, &latest); err != nil {
			return nil, err
		}
		if len(latest) > 0 {
			if err = json.Unmarshal(latest, &item.LatestExecution); err != nil {
				return nil, err
			}
		}
		var saved []WorkbenchTrigger
		if err = json.Unmarshal(triggersRaw, &saved); err != nil {
			return nil, err
		}
		item.Triggers = []WorkbenchTrigger{{Key: "manual:" + item.Key, Type: "manual", Enabled: true, Revision: 1}}
		for _, trigger := range saved {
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

func (s *AegissStore) attachContinuity(ctx context.Context, e *Exploration) {
	if s == nil || e == nil || e.ID <= 0 {
		return
	}
	root := e.ID
	var childRoot int64
	err := s.pool.QueryRowContext(ctx, `SELECT g.root_id FROM public.research_fires f
 JOIN public.workbench_triggers g ON g.project_id=f.project_id AND g.id=f.trigger_id
 WHERE f.exploration_id=$1 AND NOT f.in_place LIMIT 1`, e.ID).Scan(&childRoot)
	if err == nil && childRoot > 0 {
		root = childRoot
	}
	e.RootID = root
	e.RunOrdinal = 1
	e.ExecutionCount = 1
	execs, err := s.WorkbenchExecutions(ctx, e.ProjectID, fmt.Sprintf("react:%d", root))
	if err != nil || len(execs) == 0 {
		return
	}
	e.ExecutionCount = len(execs)
	for _, item := range execs {
		if item.ExplorationID != nil && *item.ExplorationID == e.ID && item.Revision == e.Revision {
			e.RunOrdinal = item.Ordinal
			return
		}
	}
}

func parseWorkbenchRoot(key string) (int64, error) {
	id, ok := strings.CutPrefix(key, "react:")
	if !ok {
		return 0, sql.ErrNoRows
	}
	root, err := strconv.ParseInt(id, 10, 64)
	if err != nil || root <= 0 {
		return 0, sql.ErrNoRows
	}
	return root, nil
}

// DeleteWorkbenchExecution removes one historical or child run. The live root
// task is deleted through DeleteExploration after its child runs are gone.
func (s *AegissStore) DeleteWorkbenchExecution(ctx context.Context, project int64, taskKey, executionKey string, hooks DeletionHooks) error {
	root, err := parseWorkbenchRoot(taskKey)
	if err != nil {
		return err
	}
	execs, err := s.WorkbenchExecutions(ctx, project, taskKey)
	if err != nil {
		return err
	}
	var target *WorkbenchExecution
	for i := range execs {
		if execs[i].Key == executionKey {
			target = &execs[i]
			break
		}
	}
	if target == nil {
		return sql.ErrNoRows
	}
	if target.ExplorationID != nil && *target.ExplorationID != root {
		return s.DeleteExploration(ctx, *target.ExplorationID, hooks)
	}
	var liveRev int64
	var liveStatus string
	if err = s.pool.QueryRowContext(ctx, `SELECT revision,status FROM public.explorations WHERE project_id=$1 AND id=$2`, project, root).Scan(&liveRev, &liveStatus); err != nil {
		return err
	}
	if target.Revision == liveRev {
		return ErrAegissConflict
	}
	if liveStatus == "open" && target.Status == "open" {
		return DeletionBlockers{{Task: root}}
	}
	return s.deleteArchivedRunRevision(ctx, project, root, target.Revision)
}

func (s *AegissStore) deleteArchivedRunRevision(ctx context.Context, project, root, revision int64) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var liveRev int64
	if err = tx.QueryRowContext(ctx, `SELECT revision FROM public.explorations WHERE id=$1 FOR UPDATE`, root).Scan(&liveRev); err != nil {
		return err
	}
	if revision >= liveRev {
		return ErrAegissConflict
	}
	var exists bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM public.exploration_revisions WHERE exploration_id=$1 AND revision=$2 AND run_archived)`, root, revision).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return sql.ErrNoRows
	}
	for _, item := range []struct {
		table, query string
		project      bool
	}{
		{"exploration_deliveries", `DELETE FROM public.exploration_deliveries WHERE exploration_id=$1 AND revision=$2`, false},
		{"execution_receipts", `DELETE FROM public.execution_receipts WHERE exploration_id=$1 AND revision=$2`, false},
		{"exploration_attempts", `DELETE FROM public.exploration_attempts WHERE exploration_id=$1 AND revision=$2`, false},
		{"exploration_proof_gaps", `DELETE FROM public.exploration_proof_gaps WHERE exploration_id=$1 AND revision=$2`, false},
		{"exploration_requirements", `DELETE FROM public.exploration_requirements WHERE exploration_id=$1 AND revision=$2`, false},
		// Detach knowledge provenance for nodes in the deleted revision so the FK
		// on knowledge_versions(source_task, source_node) does not block deletion,
		// while preventing invalid/non-confirmed sources from reviving as active.
		{"knowledge_versions", `UPDATE public.knowledge_versions k
 SET source_task=NULL,source_node=NULL,
  state=CASE WHEN k.state='verified' AND (n.kind<>'fact' OR n.state<>'confirmed')
   THEN 'withdrawn' ELSE k.state END
 FROM public.exploration_nodes n
 WHERE k.source_task=$1 AND k.source_node=n.id AND n.exploration_id=$1 AND n.revision=$2`, false},
		{"exploration_nodes", `DELETE FROM public.exploration_nodes WHERE exploration_id=$1 AND revision=$2`, false},
		{"exploration_revisions", `DELETE FROM public.exploration_revisions WHERE exploration_id=$1 AND revision=$2 AND run_archived`, false},
		{"research_fires", `DELETE FROM public.research_fires WHERE project_id=$3 AND exploration_id=$1 AND in_place AND exploration_revision=$2`, true},
	} {
		var present bool
		if err = tx.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, "public."+item.table).Scan(&present); err != nil {
			return err
		}
		if !present {
			continue
		}
		args := []any{root, revision}
		if item.project {
			args = append(args, project)
		}
		if _, err = tx.ExecContext(ctx, item.query, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}
