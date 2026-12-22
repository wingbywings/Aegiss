package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/wingbywings/Aegiss/internal/capability"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

type AgentRole struct {
	Settings         ToolSettings `json:"-"`
	Tools            AgentTools   `json:"tools"`
	Key              string       `json:"key"`
	Version          int          `json:"version"`
	Kind             string       `json:"kind"`
	Label            string       `json:"label"`
	Model            string       `json:"-"`
	Locked           bool         `json:"-"`
	ThinkingDisabled bool         `json:"-"`
}

var defaultRoles = []AgentRole{
	{Key: "main", Kind: "main", Label: "Main"},
	{Key: "planner", Kind: "planner", Label: "Planner"},
	{Key: "subplanner", Kind: "subplanner", Label: "Subplanner"},
	{Key: "worker", Kind: "worker", Label: "Worker"},
}

// Legacy sessions keep their domain-specific tools and labels. All worker
// slots share Worker, and delegated planners use Planner.
const roleModelJoin = ` JOIN public.global_role_models m ON m.role_key=CASE WHEN v.kind='subplanner' THEN 'planner' ELSE v.kind END `
const roleFields = "v.role_key,v.version,v.kind,v.label,m.model,m.model_locked,v.tools,(SELECT agent_tool_settings FROM public.projects WHERE id=v.project_id)"

func scanRole(row aegissScanner) (AgentRole, error) {
	var item AgentRole
	err := row.Scan(&item.Key, &item.Version, &item.Kind, &item.Label, &item.Model, &item.Locked, &item.Tools, &item.Settings)
	return item, err
}

func ensureDefaultRole(ctx context.Context, tx *sql.Tx, project int64, fallback AgentRole) error {
	_, err := tx.ExecContext(ctx, `WITH added AS (
		INSERT INTO public.agent_roles(project_id,role_key,current_version)
		VALUES ($1,$2,1) ON CONFLICT DO NOTHING RETURNING project_id,role_key
	)
	INSERT INTO public.agent_versions(project_id,role_key,version,kind,label)
	SELECT project_id,role_key,1,$3,$4 FROM added`, project, fallback.Key, fallback.Kind, fallback.Label)
	return err
}

func (s *AegissStore) ListAgentRoles(ctx context.Context, project int64) ([]AgentRole, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	// Fill in roles without a saved tool version in the same model snapshot.
	defaults, err := json.Marshal(defaultRoles)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `WITH saved AS (
        SELECT v.project_id,v.role_key,v.version,v.kind,v.label,v.tools FROM public.agent_roles r
        JOIN public.agent_versions v ON (v.project_id,v.role_key,v.version)=(r.project_id,r.role_key,r.current_version)
        WHERE r.project_id=$1
    ), roles AS (
        SELECT * FROM saved
        UNION ALL
        SELECT $1,d.key,1,d.kind,d.label,NULL FROM jsonb_to_recordset($2::jsonb) AS d(key text,kind text,label text)
        WHERE NOT EXISTS (SELECT FROM saved WHERE role_key=d.key)
    ) SELECT `+roleFields+` FROM roles v`+roleModelJoin+`ORDER BY v.role_key`, project, defaults)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []AgentRole{}
	for rows.Next() {
		item, err := scanRole(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) SaveAgentRole(ctx context.Context, project int64, item AgentRole, expected int) (AgentRole, error) {
	if item.Model != "" || item.Locked || !capability.ValidAgentTools(item.Kind, item.Tools) {
		return item, ErrAegissConflict
	}
	if _, err := s.GetProject(ctx, project); err != nil {
		return item, err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return item, err
	}
	defer tx.Rollback()
	item, err = saveRoleVersion(ctx, tx, project, item, expected)
	if err != nil {
		return item, err
	}
	return item, tx.Commit()
}

func saveRoleVersion(ctx context.Context, tx *sql.Tx, project int64, item AgentRole, expected int) (AgentRole, error) {
	for _, role := range defaultRoles {
		if role.Key == item.Key {
			if err := ensureDefaultRole(ctx, tx, project, role); err != nil {
				return item, err
			}
		}
	}
	if expected == 0 {
		result, err := tx.ExecContext(ctx, `INSERT INTO public.agent_roles(project_id,role_key,current_version)
			VALUES($1,$2,1) ON CONFLICT DO NOTHING`, project, item.Key)
		if err != nil {
			return item, err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return item, ErrAegissConflict
		}
		item.Version = 1
	} else {
		var kind string
		err := tx.QueryRowContext(ctx, `SELECT r.current_version,v.kind FROM public.agent_roles r JOIN public.agent_versions v
			ON (v.project_id,v.role_key,v.version)=(r.project_id,r.role_key,r.current_version)
			WHERE r.project_id=$1 AND r.role_key=$2 FOR UPDATE OF r`, project, item.Key).Scan(&item.Version, &kind)
		if err != nil {
			return item, err
		}
		if item.Version != expected || kind != item.Kind {
			return item, ErrAegissStale
		}
		item.Version++
		if _, err := tx.ExecContext(ctx, `UPDATE public.agent_roles SET current_version=$3 WHERE project_id=$1 AND role_key=$2`,
			project, item.Key, item.Version); err != nil {
			return item, err
		}
	}
	var tools any
	if item.Tools != nil {
		raw, err := json.Marshal(item.Tools)
		if err != nil {
			return item, err
		}
		tools = raw
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO public.agent_versions(project_id,role_key,version,kind,label,tools)
		VALUES ($1,$2,$3,$4,$5,$6)`, project, item.Key, item.Version, item.Kind, item.Label, tools)
	if err != nil {
		return item, err
	}
	return item, nil
}

type AgentSession struct {
	ID         int64           `json:"id,string"`
	ParentID   int64           `json:"parent_id,string,omitempty"`
	AttemptID  int64           `json:"attempt_id,string,omitempty"`
	Role       AgentRole       `json:"role"`
	Generation int64           `json:"run_generation"`
	Claim      int64           `json:"claim_revision"`
	Path       string          `json:"path"`
	Depth      int             `json:"depth"`
	Snapshot   json.RawMessage `json:"snapshot"`
	State      string          `json:"state"`
}

const sessionFields = "s.id,coalesce(s.parent_id,0),coalesce(s.attempt_id,0)," + roleFields +
	",s.run_generation,s.claim_revision,s.path,s.depth,s.snapshot-'worker_drafts'-'worker_goal',s.state"
const sessionJoin = ` FROM public.agent_sessions s JOIN public.agent_versions v
	ON (s.project_id,s.role_key,s.role_version)=(v.project_id,v.role_key,v.version) ` + roleModelJoin

func scanAgentSession(row aegissScanner) (AgentSession, error) {
	var s AgentSession
	err := row.Scan(&s.ID, &s.ParentID, &s.AttemptID, &s.Role.Key, &s.Role.Version, &s.Role.Kind, &s.Role.Label, &s.Role.Model, &s.Role.Locked, &s.Role.Tools, &s.Role.Settings,
		&s.Generation, &s.Claim, &s.Path, &s.Depth, &s.Snapshot, &s.State)
	return s, err
}

func insertAgentTrace(ctx context.Context, tx *sql.Tx, run ProjectRun, session int64, kind, reference string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO public.agent_trace(project_id,run_id,session_id,kind,reference)
		VALUES($1,$2,$3,$4,$5)`, run.ProjectID, run.ID, session, kind, reference)
	return err
}

type sessionScope struct {
	TaskRevision int      `json:"task_revision"`
	WorkerSlot   int      `json:"worker_slot,omitempty"`
	WorkerID     int64    `json:"worker_id,string,omitempty"`
	WorkerState  string   `json:"worker_state,omitempty"`
	WorkerGoal   string   `json:"worker_goal,omitempty"`
	Inputs       []string `json:"inputs,omitempty"`
	Outputs      []string `json:"outputs,omitempty"`
	Entities     []string `json:"entities,omitempty"`
	Step         string   `json:"step,omitempty"`
}

func bindRunRole(ctx context.Context, tx *sql.Tx, run ProjectRun, key string) error {
	for _, role := range defaultRoles {
		if key == role.Key {
			if err := ensureDefaultRole(ctx, tx, run.ProjectID, role); err != nil {
				return err
			}
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO public.run_role_bindings(project_id,run_id,role_key,version)
		SELECT project_id,$2,role_key,current_version FROM public.agent_roles WHERE project_id=$1 AND role_key=$3
		ON CONFLICT DO NOTHING`, run.ProjectID, run.ID, key)
	return err
}

func insertAgentSession(ctx context.Context, tx *sql.Tx, run ProjectRun, parent, attempt int64,
	key, kind, path string, depth int, scope sessionScope) (AgentSession, error) {
	if key == "" {
		key = kind
	}
	if err := bindRunRole(ctx, tx, run, key); err != nil {
		return AgentSession{}, err
	}
	scope.TaskRevision = run.TaskRevision
	raw, err := json.Marshal(scope)
	if err != nil {
		return AgentSession{}, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO public.agent_sessions(project_id,run_id,parent_id,attempt_id,role_key,role_version,
		run_generation,claim_revision,path,depth,snapshot)
		SELECT b.project_id,b.run_id,NULLIF($4::bigint,0),NULLIF($5::bigint,0),b.role_key,b.version,$6,$7,$8,$9,$10
		FROM public.run_role_bindings b JOIN public.agent_versions v ON (v.project_id,v.role_key,v.version)=(b.project_id,b.role_key,b.version)
		WHERE b.project_id=$1 AND b.run_id=$2 AND b.role_key=$3 AND v.kind=$11 RETURNING id`,
		run.ProjectID, run.ID, key, parent, attempt, run.Generation, run.Revision, path, depth, raw, kind).Scan(&id)
	if err != nil {
		return AgentSession{}, err
	}
	if err := insertAgentTrace(ctx, tx, run, id, "session.started", path); err != nil {
		return AgentSession{}, err
	}
	return scanAgentSession(tx.QueryRowContext(ctx, `SELECT `+sessionFields+sessionJoin+
		`WHERE s.project_id=$1 AND s.run_id=$2 AND s.id=$3`, run.ProjectID, run.ID, id))
}

func lockPlanningClaim(ctx context.Context, tx *sql.Tx, claim RunPlanning) error {
	return lockRunLease(ctx, tx, claim.Run, "planning")
}

func lockRunLease(ctx context.Context, tx *sql.Tx, run ProjectRun, state string) error {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM public.runs WHERE project_id=$1 AND id=$2 AND revision=$3
		AND generation=$4 AND state=$5 AND plan_lease_until>clock_timestamp() FOR UPDATE`, run.ProjectID, run.ID, run.Revision, run.Generation, state).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	return err
}

func (s *AegissStore) StartSubplanner(ctx context.Context, claim RunPlanning, parent AgentSession, goal taskplan.Subgoal) (AgentSession, error) {
	return s.startDelegate(ctx, claim, parent, goal, "subplanner", 0)
}
func (s *AegissStore) StartWorker(ctx context.Context, claim RunPlanning, parent AgentSession, goal taskplan.Subgoal, slot int) (AgentSession, error) {
	if slot < 1 || slot > claim.Run.Workers {
		return AgentSession{}, ErrAegissConflict
	}
	return s.startDelegate(ctx, claim, parent, goal, "worker", slot)
}
func (s *AegissStore) startDelegate(ctx context.Context, claim RunPlanning, parent AgentSession, goal taskplan.Subgoal, kind string, slot int) (AgentSession, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return AgentSession{}, err
	}
	defer tx.Rollback()
	if err := lockPlanningClaim(ctx, tx, claim); err != nil {
		return AgentSession{}, err
	}
	var depth, count int
	var path string
	err = tx.QueryRowContext(ctx, `SELECT depth,path FROM public.agent_sessions WHERE project_id=$1 AND run_id=$2 AND id=$3
		AND claim_revision=$4 AND state='active'`, claim.Run.ProjectID, claim.Run.ID, parent.ID, claim.Run.Revision).Scan(&depth, &path)
	if err != nil {
		return AgentSession{}, err
	}
	if kind == "subplanner" {
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM public.agent_sessions WHERE project_id=$1 AND run_id=$2
			AND claim_revision=$3 AND depth>0 AND NOT (snapshot ? 'worker_slot')`, claim.Run.ProjectID, claim.Run.ID, claim.Run.Revision).Scan(&count)
		if err != nil {
			return AgentSession{}, err
		}
	}
	if depth >= taskplan.MaxDelegationDepth || count >= taskplan.MaxDelegations {
		return AgentSession{}, ErrAegissConflict
	}
	if kind == "worker" && goal.Role == "" {
		goal.Role, err = slotRole(ctx, tx, claim.Run.ProjectID, slot)
		if err != nil {
			return AgentSession{}, err
		}
	}
	child, err := insertAgentSession(ctx, tx, claim.Run, parent.ID, 0, goal.Role, kind, path+"/"+goal.Key, depth+1,
		sessionScope{Inputs: goal.Inputs, Outputs: goal.Outputs, WorkerSlot: slot})
	if err != nil {
		return AgentSession{}, err
	}
	if err := recordSubgoalAssignment(ctx, tx, claim.Run, child); err != nil {
		return AgentSession{}, err
	}
	return child, tx.Commit()
}

// Keep the inbox protocol, but retain the assignment in the trace after the message expires.
func recordSubgoalAssignment(ctx context.Context, tx *sql.Tx, run ProjectRun, child AgentSession) error {
	if _, err := writeAgentMessage(ctx, tx, run, child.ParentID, child.ID, "assigned", "Subgoal assigned.", time.Hour, 0); err != nil {
		return err
	}
	return insertAgentTrace(ctx, tx, run, child.ID, "subgoal.assigned", child.Path)
}

func (s *AegissStore) SubmitAgentProposal(ctx context.Context, claim RunPlanning, session AgentSession, steps []taskplan.Step) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockPlanningClaim(ctx, tx, claim); err != nil {
		return err
	}
	raw, err := json.Marshal(steps)
	if err != nil {
		return err
	}
	var parent int64
	err = tx.QueryRowContext(ctx, `UPDATE public.agent_sessions SET state='completed',ended_at=clock_timestamp()
		WHERE project_id=$1 AND run_id=$2 AND id=$3 AND claim_revision=$4 AND state='active' AND parent_id IS NOT NULL
		RETURNING parent_id`, claim.Run.ProjectID, claim.Run.ID, session.ID, claim.Run.Revision).Scan(&parent)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.agent_proposals(project_id,run_id,session_id,parent_id,steps)
		VALUES($1,$2,$3,$4,$5)`, claim.Run.ProjectID, claim.Run.ID, session.ID, parent, raw)
	if err != nil {
		return err
	}
	if _, err := writeAgentMessage(ctx, tx, claim.Run, session.ID, parent, fmt.Sprintf("proposal:%d", session.ID), "Proposal ready.", time.Hour, 0); err != nil {
		return err
	}
	if err := insertAgentTrace(ctx, tx, claim.Run, session.ID, "proposal.submitted", session.Path); err != nil {
		return err
	}
	return tx.Commit()
}

func finishPlanningSessions(ctx context.Context, tx *sql.Tx, claim RunPlanning, valid bool) error {
	state, proposal := "interrupted", "discarded"
	if valid {
		state, proposal = "completed", "committed"
	}
	_, err := tx.ExecContext(ctx, `UPDATE public.agent_sessions SET state=$4,ended_at=clock_timestamp()
		WHERE project_id=$1 AND run_id=$2 AND claim_revision=$3 AND state='active'`, claim.Run.ProjectID, claim.Run.ID, claim.Run.Revision, state)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.agent_proposals p SET state=$4 FROM public.agent_sessions s
		WHERE (s.project_id,s.run_id,s.id)=(p.project_id,p.run_id,p.session_id)
		AND s.project_id=$1 AND s.run_id=$2 AND s.claim_revision=$3 AND p.state='proposed'`,
		claim.Run.ProjectID, claim.Run.ID, claim.Run.Revision, proposal)
	return err
}

func (s *AegissStore) ListAgentSessions(ctx context.Context, project, run, after int64, limit int) ([]AgentSession, error) {
	if _, err := s.GetProjectRun(ctx, project, run); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+sessionFields+sessionJoin+
		`WHERE s.project_id=$1 AND s.run_id=$2 AND s.id>$3 ORDER BY s.id LIMIT $4`, project, run, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []AgentSession{}
	for rows.Next() {
		item, err := scanAgentSession(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) RenewPlanningClaim(ctx context.Context, claim RunPlanning) error {
	result, err := s.pool.ExecContext(ctx, `UPDATE public.runs SET plan_lease_until=clock_timestamp()+interval '45 seconds'
		WHERE project_id=$1 AND id=$2 AND generation=$3 AND revision=$4 AND state='planning' AND plan_lease_until>clock_timestamp()`,
		claim.Run.ProjectID, claim.Run.ID, claim.Run.Generation, claim.Run.Revision)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrAegissStale
	}
	return nil
}

// StopIntent fences a late worker response against the current planning lease.
func (s *AegissStore) StopIntent(ctx context.Context, claim RunPlanning, worker AgentSession) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockPlanningClaim(ctx, tx, claim); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE public.agent_sessions SET state='interrupted',ended_at=clock_timestamp()
 WHERE project_id=$1 AND run_id=$2 AND claim_revision=$3 AND parent_id=$4 AND id=$5 AND state='active' AND attempt_id IS NULL`,
		claim.Run.ProjectID, claim.Run.ID, claim.Run.Revision, claim.Session.ID, worker.ID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrAegissStale
	}
	if err = insertAgentTrace(ctx, tx, claim.Run, worker.ID, "intent.stopped", worker.Path); err != nil {
		return err
	}
	return tx.Commit()
}
