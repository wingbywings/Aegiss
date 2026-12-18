package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/wingbywings/Aegiss/internal/objective"
)

// Only expose whether this interruption requests input, never the question itself.
const runNeedsInputSQL = `r.state='waiting' AND EXISTS (
 SELECT 1 FROM public.run_events e WHERE (e.project_id,e.run_id,e.revision)=(r.project_id,r.id,r.revision)
 AND e.kind='run.waiting' AND e.payload->>'kind'='stalled' AND e.payload->>'needs_input'='true')`

// Owner-only queries. Fields here deliberately exclude prompts, raw model replies and receipts.
func (s *AegissStore) TaskIndex(ctx context.Context, project, after int64, limit int) ([]json.RawMessage, error) {
	return s.workspaceRows(ctx, `SELECT jsonb_build_object(
 'id',t.id::text,'project',t.project_id::text,'revision',t.revision,'version',t.edit_version,
 'name',t.display_name,'remark',t.remark,'category',t.category,'pinned',t.pinned,'archived',t.state='archived',
 'created',t.created_at,'goal',v.definition->>'goal','description',coalesce(v.definition->>'description',''),
 'chain',t.model_chain,'workers',coalesce(nullif(t.worker_override,0),nullif((v.definition->>'workers')::int,0),2),'timeout',t.timeout_minutes,
 'related',coalesce(v.definition#>'{options,related}','[]'::jsonb),
 'run',r.id::text,'run_revision',r.revision,'state',coalesce(r.state,'draft'),'started',r.started_work_at,
 'needs_input',coalesce(`+runNeedsInputSQL+`,false),
 'updated',(SELECT max(created_at) FROM public.run_events WHERE project_id=t.project_id AND run_id=r.id),
 'active',CASE WHEN r.state='planning' THEN (SELECT count(*) FROM public.agent_sessions WHERE project_id=t.project_id AND run_id=r.id AND claim_revision=r.revision AND state='active' AND snapshot->>'worker_state'='running')
 ELSE (SELECT count(*) FROM public.run_attempts WHERE project_id=t.project_id AND run_id=r.id AND state='running' AND generation=r.generation) END,
 'tokens',(SELECT coalesce(sum(coalesce((usage->>'input_tokens')::bigint,0)+coalesce((usage->>'output_tokens')::bigint,0)),0) FROM public.model_calls WHERE project_id=t.project_id AND run_id=r.id),
 'done',(SELECT count(*) FROM public.run_steps WHERE project_id=t.project_id AND run_id=r.id AND NOT retired AND state='succeeded'),
 'total',(SELECT count(*) FROM public.run_steps WHERE project_id=t.project_id AND run_id=r.id AND NOT retired))
 FROM public.tasks t JOIN public.task_revisions v ON (v.project_id,v.task_id,v.revision)=(t.project_id,t.id,t.revision)
 LEFT JOIN LATERAL (SELECT * FROM public.runs WHERE project_id=t.project_id AND task_id=t.id ORDER BY id DESC LIMIT 1) r ON true
 WHERE t.id>$2 AND ($1::bigint=0 OR t.project_id=$1) AND t.deleted_at IS NULL ORDER BY t.id LIMIT $3`, project, after, limit)
}
func (s *AegissStore) workspaceRows(ctx context.Context, q string, args ...any) ([]json.RawMessage, error) {
	rows, err := s.pool.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []json.RawMessage{}
	for rows.Next() {
		var row json.RawMessage
		if err := rows.Scan(&row); err != nil {
			return nil, err
		}
		items = append(items, row)
	}
	return items, rows.Err()
}
func (s *AegissStore) DeskRecords(ctx context.Context, project int64, kind string) ([]json.RawMessage, error) {
	const join = ` JOIN public.runs r ON r.project_id=x.project_id AND r.id=x.run_id JOIN public.tasks t ON t.project_id=r.project_id AND t.id=r.task_id `
	var q string
	switch kind {
	case "calls":
		q = `SELECT jsonb_build_object('id',x.id::text,'at',x.created_at,'label',x.model,'state',x.state,'input',x.usage->'input_tokens','output',x.usage->'output_tokens','cost',x.used_micros,'session',x.session_id::text,` + deskKeys + `) FROM public.model_calls x` + join
	case "tools":
		q = `SELECT jsonb_build_object('id',x.id::text,'at',a.created_at,'end',a.ended_at,'label',st.spec->>'operation','step',x.step_key,'state',x.state,'session',a.id::text,` + deskKeys + `) FROM public.run_attempts x` + join + ` JOIN public.run_steps st ON (st.project_id,st.run_id,st.step_key)=(x.project_id,x.run_id,x.step_key) LEFT JOIN public.agent_sessions a ON (a.project_id,a.run_id,a.attempt_id)=(x.project_id,x.run_id,x.id)`
	case "events":
		q = `SELECT jsonb_build_object('id',x.id::text,'at',x.created_at,'label',x.kind,'state',x.payload->>'state',` + deskKeys + `) FROM public.run_events x` + join
	default:
		return nil, ErrAegissConflict
	}
	return s.workspaceRows(ctx, q+` WHERE ($1::bigint=0 OR r.project_id=$1) AND t.deleted_at IS NULL ORDER BY x.id DESC LIMIT 1000`, project)
}

const deskKeys = `'run',r.id::text,'task',r.task_id::text,'name',t.display_name,'project',r.project_id::text`

type TaskEdit struct {
	Name     string   `json:"name"`
	Remark   string   `json:"remark"`
	Category string   `json:"category"`
	Pinned   bool     `json:"pinned"`
	Chain    []string `json:"chain"`
	Timeout  int      `json:"timeout"`
	Workers  int      `json:"workers"`
	Action   string   `json:"action"`
}

type TaskRunConflict struct {
	Run        int64  `json:"run,string"`
	State      string `json:"state"`
	NeedsInput bool   `json:"needs_input"`
}

func (e *TaskRunConflict) Error() string {
	return fmt.Sprintf("Run #%d is still open (%s)", e.Run, e.State)
}

func (e *TaskRunConflict) Unwrap() error { return ErrAegissConflict }

func (s *AegissStore) EditTask(ctx context.Context, p, id int64, version int, v TaskEdit) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state string
	var ver int
	if err = tx.QueryRowContext(ctx, `SELECT state,edit_version FROM public.tasks WHERE project_id=$1 AND id=$2 AND deleted_at IS NULL FOR UPDATE`, p, id).Scan(&state, &ver); err != nil {
		return err
	}
	if ver != version {
		return ErrAegissStale
	}
	switch v.Action {
	case "archive", "delete":
		var blocker TaskRunConflict
		err = tx.QueryRowContext(ctx, `SELECT r.id,r.state,`+runNeedsInputSQL+`
 FROM public.runs r WHERE r.project_id=$1 AND r.task_id=$2
 AND r.state NOT IN ('completed','failed','cancelled','partial') ORDER BY r.id DESC LIMIT 1`, p, id).
			Scan(&blocker.Run, &blocker.State, &blocker.NeedsInput)
		if err == nil {
			return &blocker
		}
		if err != sql.ErrNoRows {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE public.tasks SET state='archived',deleted_at=CASE WHEN $3 THEN now() END WHERE project_id=$1 AND id=$2`, p, id, v.Action == "delete")
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE public.objectives SET state=CASE WHEN $3 THEN 'closed' ELSE 'paused' END,revision=revision+1 WHERE project_id=$1 AND task_id=$2 AND state<>'closed'`, p, id, v.Action == "delete")
		}
	case "restore":
		if state != "archived" {
			return ErrAegissConflict
		}
		_, err = tx.ExecContext(ctx, `UPDATE public.tasks SET state=CASE WHEN EXISTS(SELECT 1 FROM public.runs WHERE project_id=$1 AND task_id=$2) THEN 'active' ELSE 'draft' END WHERE project_id=$1 AND id=$2`, p, id)
	case "edit":
		_, err = tx.ExecContext(ctx, `UPDATE public.tasks SET display_name=$3,remark=$4,category=$5,pinned=$6 WHERE project_id=$1 AND id=$2`, p, id, v.Name, v.Remark, v.Category, v.Pinned)
	case "execution":
		if state == "archived" || v.Workers < 1 || v.Workers > 2 {
			return ErrAegissConflict
		}
		data, _ := json.Marshal(v.Chain)
		_, err = tx.ExecContext(ctx, `UPDATE public.tasks SET model_chain=$3,timeout_minutes=$4,worker_override=$5 WHERE project_id=$1 AND id=$2`, p, id, data, v.Timeout, v.Workers)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE public.runs SET worker_limit=$3 WHERE project_id=$1 AND task_id=$2 AND state NOT IN ('completed','failed','partial','cancelled')`, p, id, v.Workers)
		}
	default:
		return ErrAegissConflict
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.tasks SET edit_version=edit_version+1 WHERE project_id=$1 AND id=$2`, p, id); err != nil {
		return err
	}
	return tx.Commit()
}

type TaskPreferences struct {
	Version    int      `json:"version"`
	Max        int      `json:"max"`
	Categories []string `json:"categories"`
	Templates  []struct {
		Name        string `json:"name"`
		Remark      string `json:"remark"`
		Category    string `json:"category"`
		Description string `json:"description"`
		Goal        string `json:"goal"`
		Workers     int    `json:"workers"`
	} `json:"templates"`
}

func (s *AegissStore) Preferences(ctx context.Context, value *TaskPreferences) (json.RawMessage, error) {
	var raw json.RawMessage
	const fields = `jsonb_build_object('version',version,'max',max_running,'templates',templates,'categories',categories)`
	if value == nil {
		err := s.pool.QueryRowContext(ctx, "SELECT "+fields+" FROM public.task_preferences WHERE id=1").Scan(&raw)
		return raw, err
	}
	templates, _ := json.Marshal(value.Templates)
	cats, _ := json.Marshal(value.Categories)
	err := s.pool.QueryRowContext(ctx, `UPDATE public.task_preferences SET max_running=$2,templates=$3,categories=$4,version=version+1 WHERE id=1 AND version=$1 RETURNING `+fields, value.Version, value.Max, templates, cats).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, ErrAegissStale
	}
	return raw, err
}
func (s *AegissStore) ModelChain(ctx context.Context, project, task int64) ([]string, error) {
	var raw []byte
	var chain []string
	if err := s.pool.QueryRowContext(ctx, `SELECT model_chain FROM public.tasks WHERE project_id=$1 AND id=$2`, project, task).Scan(&raw); err != nil {
		return nil, err
	}
	err := json.Unmarshal(raw, &chain)
	return chain, err
}

// Respect control policy and external-operation fencing even on expiry.
func (s *AegissStore) PauseExpired(ctx context.Context, project int64) error {
	var p, r, rev int64
	var reason string
	err := s.pool.QueryRowContext(ctx, `SELECT r.project_id,r.id,r.revision,CASE WHEN r.window_end<=now() THEN 'schedule_window_ended' ELSE 'task_timeout' END FROM public.runs r
 JOIN public.tasks t ON (t.project_id,t.id)=(r.project_id,r.task_id)
 JOIN public.projects p ON p.id=r.project_id
 WHERE ($1::bigint=0 OR r.project_id=$1) AND r.state IN ('queued','planning','running','evaluating','waiting')
 AND (r.window_end<=now() OR (t.timeout_minutes>0 AND r.started_work_at+t.timeout_minutes*interval '1 minute'<=now()))
 AND p.control_pause='allow' AND NOT EXISTS(SELECT 1 FROM public.run_control_operations o WHERE o.run_id=r.id AND o.request_key='deadline:'||r.revision::text)
 ORDER BY r.id LIMIT 1`, project).Scan(&p, &r, &rev, &reason)
	if err != nil {
		return err
	}
	_, err = s.ControlQueuedRun(ctx, p, r, RunControl{Actor: OwnerControlActor, Key: fmt.Sprintf("deadline:%d", rev), Revision: rev, Action: "pause", Reason: reason})
	return err
}

func (s *AegissStore) NewMain(ctx context.Context, p, id, previous int64) (AgentSession, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return AgentSession{}, err
	}
	defer tx.Rollback()
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, p, id))
	if err != nil {
		return AgentSession{}, err
	}
	var raw []byte
	var mainRevision int64
	if err = tx.QueryRowContext(ctx, `UPDATE public.agent_sessions SET state='completed',ended_at=now(),path='main/'||id::text WHERE project_id=$1 AND run_id=$2 AND path='main' AND id=$3 AND state='active' RETURNING snapshot,claim_revision`, p, id, previous).Scan(&raw, &mainRevision); err != nil {
		return AgentSession{}, err
	}
	var scope sessionScope
	if err = json.Unmarshal(raw, &scope); err != nil {
		return AgentSession{}, err
	}
	// A conversation segment is separate from the current planning claim.
	run.Revision = mainRevision
	item, err := insertAgentSession(ctx, tx, run, 0, 0, "main", "main", "main", 0, scope)
	if err != nil {
		return item, err
	}
	return item, tx.Commit()
}
func (s *AegissStore) Threads(ctx context.Context, p int64) ([]json.RawMessage, error) {
	return s.workspaceRows(ctx, `SELECT jsonb_build_object('id',id::text,'title',title,'agent',agent,'model',model,'at',updated_at) FROM public.chat_threads WHERE project_id=$1 ORDER BY updated_at DESC`, p)
}
func (s *AegissStore) Thread(ctx context.Context, p, id int64, remove bool) (json.RawMessage, error) {
	var raw json.RawMessage
	q := "SELECT history FROM public.chat_threads WHERE project_id=$1 AND id=$2"
	if remove {
		q = "DELETE FROM public.chat_threads WHERE project_id=$1 AND id=$2 RETURNING '[]'::jsonb"
	}
	err := s.pool.QueryRowContext(ctx, q, p, id).Scan(&raw)
	return raw, err
}
func (s *AegissStore) SaveThread(ctx context.Context, p, id int64, title, agent, model string, pair json.RawMessage) (string, error) {
	var ref string
	q := `UPDATE public.chat_threads SET history=(SELECT jsonb_agg(entry ORDER BY n) FROM (SELECT entry,n FROM jsonb_array_elements(history||$3::jsonb) WITH ORDINALITY AS h(entry,n) ORDER BY n DESC LIMIT 60) page),agent=$4,model=$5,updated_at=now() WHERE project_id=$1 AND id=$2 RETURNING id::text`
	if id == 0 {
		q = `INSERT INTO public.chat_threads(project_id,title,history,agent,model) VALUES($1,$2,$3,$4,$5) RETURNING id::text`
		err := s.pool.QueryRowContext(ctx, q, p, title, pair, agent, model).Scan(&ref)
		return ref, err
	}
	err := s.pool.QueryRowContext(ctx, q, p, id, pair, agent, model).Scan(&ref)
	return ref, err
}
func (s *AegissStore) Reschedule(ctx context.Context, item Objective) (Objective, error) {
	next, err := item.Schedule.Next(time.Now())
	if err != nil {
		return item, ErrAegissConflict
	}
	raw, _ := json.Marshal(item.Schedule)
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return item, err
	}
	defer tx.Rollback()
	result, err := scanObjective(tx.QueryRowContext(ctx, `UPDATE public.objectives SET name=$4,schedule=$5,next_due=$6,check_after=now(),revision=revision+1 WHERE project_id=$1 AND id=$2 AND revision=$3 AND kind='schedule' AND state<>'closed' RETURNING `+objectiveFields, item.Project, item.ID, item.Revision, item.Name, raw, next))
	if err == sql.ErrNoRows {
		return item, ErrAegissStale
	}
	if err != nil {
		return item, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.objective_fires SET state='skipped' WHERE project_id=$1 AND objective_id=$2 AND state='pending'`, item.Project, item.ID); err != nil {
		return item, err
	}
	return result, tx.Commit()
}

// Creation, optional immediate start and the first scheduled slot share one transaction and replay key.
func (s *AegissStore) CreateScheduledTask(ctx context.Context, p int64, raw json.RawMessage, name string, schedule objective.Schedule, immediate bool, key string) (Objective, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return Objective{}, err
	}
	defer tx.Rollback()
	body, err := json.Marshal([]any{raw, name, schedule, immediate})
	if err != nil {
		return Objective{}, err
	}
	req := aegissRequest{project: &p, action: "schedule-task", key: key, hash: sha256.Sum256(body)}
	prior, err := req.reserve(ctx, tx)
	if err != nil {
		return Objective{}, err
	}
	if prior != 0 {
		return scanObjective(tx.QueryRowContext(ctx, "SELECT "+objectiveFields+" FROM public.objectives WHERE project_id=$1 AND id=$2", p, prior))
	}
	now, err := dbClock(ctx, tx)
	if err != nil {
		return Objective{}, err
	}
	next, err := schedule.Next(now)
	if err != nil {
		return Objective{}, ErrAegissConflict
	}
	task, err := saveScopedTaskTx(ctx, tx, p, 0, 0, raw, key, "schedule-draft")
	if err != nil {
		return Objective{}, err
	}
	data, _ := json.Marshal(schedule)
	item, err := scanObjective(tx.QueryRowContext(ctx, `INSERT INTO public.objectives(project_id,task_id,task_revision,name,kind,schedule,next_due)VALUES($1,$2,1,$3,'schedule',$4,$5) RETURNING `+objectiveFields, p, task.ID, name, data, next))
	if err != nil {
		return item, err
	}
	if immediate {
		if _, err = createScopedRunTx(ctx, tx, p, task.ID, 1, "auto", key, "schedule-now:"); err != nil {
			return item, err
		}
	}
	if err = req.complete(ctx, tx, item.ID); err != nil {
		return item, err
	}
	return item, tx.Commit()
}
