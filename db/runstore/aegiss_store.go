package runstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

var (
	ErrAegissStale    = errors.New("revision changed")
	ErrAegissConflict = errors.New("request conflicts with existing state")
)

type Project struct {
	ID         int64     `json:"id,string"`
	Name       string    `json:"name"`
	MCPVisible bool      `json:"mcp_visible"`
	Revision   int       `json:"revision"`
	CreatedAt  time.Time `json:"created_at"`
}

type ProjectTask struct {
	ID         int64           `json:"id,string"`
	ProjectID  int64           `json:"project_id,string"`
	Revision   int             `json:"revision"`
	State      string          `json:"state"`
	Definition json.RawMessage `json:"definition"`
}

type ProjectRun struct {
	Mode         string `json:"mode"`
	Round        int    `json:"plan_round"`
	Feedback     string `json:"feedback,omitempty"`
	More         bool   `json:"more_work,omitempty"`
	Workers      int    `json:"workers"`
	ID           int64  `json:"id,string"`
	ProjectID    int64  `json:"project_id,string"`
	TaskID       int64  `json:"task_id,string"`
	TaskRevision int    `json:"task_revision"`
	State        string `json:"state"`
	Generation   int64  `json:"generation"`
	Revision     int64  `json:"revision"`
	LastSeq      int64  `json:"last_seq"`
}

func (s *AegissStore) SetInitialPassword(ctx context.Context, hash []byte) error {
	result, err := s.pool.ExecContext(ctx, `INSERT INTO public.accounts(password_hash) VALUES ($1) ON CONFLICT DO NOTHING`, hash)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err == nil && rows == 0 {
		return ErrAegissConflict
	}
	return err
}

func (s *AegissStore) PasswordHash(ctx context.Context) ([]byte, error) {
	var hash []byte
	err := s.pool.QueryRowContext(ctx, `SELECT password_hash FROM public.accounts WHERE id = 1`).Scan(&hash)
	return hash, err
}

func (s *AegissStore) SaveSession(ctx context.Context, hash []byte, expires time.Time) error {
	_, err := s.pool.ExecContext(ctx, `INSERT INTO public.auth_sessions(token_hash, account_id, expires_at) VALUES ($1, 1, $2)`, hash, expires)
	return err
}

func (s *AegissStore) SessionValid(ctx context.Context, hash []byte) (bool, error) {
	var valid bool
	err := s.pool.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM public.auth_sessions WHERE token_hash = $1 AND expires_at > now()
	)`, hash).Scan(&valid)
	return valid, err
}

func (s *AegissStore) DeleteSession(ctx context.Context, hash []byte) error {
	_, err := s.pool.ExecContext(ctx, `DELETE FROM public.auth_sessions WHERE token_hash = $1`, hash)
	return err
}

type aegissScanner interface{ Scan(...any) error }

func scanProject(row aegissScanner) (Project, error) {
	var p Project
	err := row.Scan(&p.ID, &p.Name, &p.MCPVisible, &p.Revision, &p.CreatedAt)
	return p, err
}

const projectFields = "id, name, mcp_visible, revision, created_at"

func (s *AegissStore) CreateProject(ctx context.Context, name, key string) (Project, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()
	// Keep pre-upgrade idempotency hashes for existing domains.
	request := aegissRequest{action: "create-project", key: key, hash: sha256.Sum256([]byte("standard\n" + name))}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return Project{}, err
	}
	if prior != 0 {
		return scanProject(tx.QueryRowContext(ctx, `SELECT `+projectFields+` FROM public.projects WHERE id = $1`, prior))
	}
	p, err := scanProject(tx.QueryRowContext(ctx, `
		INSERT INTO public.projects(name) VALUES ($1) RETURNING `+projectFields, name))
	if err != nil {
		return Project{}, err
	}
	// Older domains without a settings row retain their original recall default.
	if _, err := tx.ExecContext(ctx, `INSERT INTO public.knowledge_settings(project_id, recall, extract) VALUES ($1, false, false)`, p.ID); err != nil {
		return Project{}, err
	}
	if err := request.complete(ctx, tx, p.ID); err != nil {
		return Project{}, err
	}
	return p, tx.Commit()
}

func (s *AegissStore) GetProject(ctx context.Context, id int64) (Project, error) {
	return scanProject(s.pool.QueryRowContext(ctx, `SELECT `+projectFields+` FROM public.projects WHERE id = $1`, id))
}

func (s *AegissStore) ListProjects(ctx context.Context, after int64, limit int) ([]Project, error) {
	return s.listProjects(ctx, after, limit, false)
}

func (s *AegissStore) ListMCPProjects(ctx context.Context, after int64, limit int) ([]Project, error) {
	return s.listProjects(ctx, after, limit, true)
}

func (s *AegissStore) listProjects(ctx context.Context, after int64, limit int, mcpOnly bool) ([]Project, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT `+projectFields+`
		FROM public.projects WHERE id > $1 AND (NOT $3 OR mcp_visible) ORDER BY id LIMIT $2`, after, limit, mcpOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := []Project{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

func (s *AegissStore) UpdateProject(ctx context.Context, id int64, revision int, name *string, visible *bool) (Project, error) {
	p, err := scanProject(s.pool.QueryRowContext(ctx, `
		UPDATE public.projects SET name = COALESCE($3, name), mcp_visible = COALESCE($4, mcp_visible), revision = revision + 1
		WHERE id = $1 AND revision = $2 RETURNING `+projectFields, id, revision, name, visible))
	if errors.Is(err, sql.ErrNoRows) {
		if _, getErr := s.GetProject(ctx, id); getErr != nil {
			return Project{}, getErr
		}
		return Project{}, ErrAegissStale
	}
	return p, err
}

const taskSelect = `
	SELECT t.id, t.project_id, t.revision, t.state, r.definition
	FROM public.tasks t JOIN public.task_revisions r
		ON (t.project_id,t.id,t.revision) = (r.project_id,r.task_id,r.revision)
`

func scanProjectTask(row aegissScanner) (ProjectTask, error) {
	var task ProjectTask
	err := row.Scan(&task.ID, &task.ProjectID, &task.Revision, &task.State, &task.Definition)
	return task, err
}

func (s *AegissStore) GetProjectTask(ctx context.Context, project, id int64) (ProjectTask, error) {
	return scanProjectTask(s.pool.QueryRowContext(ctx, taskSelect+`WHERE t.project_id = $1 AND t.id = $2`, project, id))
}

func (s *AegissStore) ListProjectTasks(ctx context.Context, project, after int64, limit int) ([]ProjectTask, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, taskSelect+`WHERE t.project_id = $1 AND t.deleted_at IS NULL AND t.id > $2 ORDER BY t.id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []ProjectTask{}
	for rows.Next() {
		task, err := scanProjectTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func (s *AegissStore) SaveProjectTask(ctx context.Context, project, taskID int64, expected int, definition json.RawMessage, key string) (ProjectTask, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ProjectTask{}, err
	}
	defer tx.Rollback()
	task, err := saveProjectTaskTx(ctx, tx, project, taskID, expected, definition, key)
	if err != nil {
		return task, err
	}
	return task, tx.Commit()
}

func saveProjectTaskTx(ctx context.Context, tx *sql.Tx, project, taskID int64, expected int, definition json.RawMessage, key string) (ProjectTask, error) {
	return saveScopedTaskTx(ctx, tx, project, taskID, expected, definition, key, "create-task")
}

func saveScopedTaskTx(ctx context.Context, tx *sql.Tx, project, taskID int64, expected int, definition json.RawMessage, key, action string) (ProjectTask, error) {
	var err error
	task := ProjectTask{ProjectID: project, Definition: definition}
	request := aegissRequest{project: &project, action: action, key: key, hash: sha256.Sum256(definition)}
	if taskID == 0 {
		var exists int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM public.projects WHERE id = $1`, project).Scan(&exists); err != nil {
			return ProjectTask{}, err
		}
		prior, reserveErr := request.reserve(ctx, tx)
		if reserveErr != nil {
			return ProjectTask{}, reserveErr
		}
		if prior != 0 {
			return scanProjectTask(tx.QueryRowContext(ctx, taskSelect+`WHERE t.project_id = $1 AND t.id = $2`, project, prior))
		}
		err = tx.QueryRowContext(ctx, `
			INSERT INTO public.tasks(project_id) SELECT id FROM public.projects WHERE id = $1
			RETURNING id, revision, state`, project).Scan(&task.ID, &task.Revision, &task.State)
	} else {
		task.ID = taskID
		err = tx.QueryRowContext(ctx, `
			SELECT revision, state FROM public.tasks WHERE project_id = $1 AND id = $2 FOR UPDATE
		`, project, taskID).Scan(&task.Revision, &task.State)
		if err == nil {
			var bound bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.evolution_task_bindings WHERE project_id=$1 AND task_id=$2)`, project, taskID).Scan(&bound)
			if err == nil && bound {
				err = ErrAegissConflict
			}
		}
		if err == nil && task.State == "archived" {
			return task, ErrAegissConflict
		}
		if err == nil && task.Revision != expected {
			return ProjectTask{}, ErrAegissStale
		}
		if err == nil {
			task.Revision++
			_, err = tx.ExecContext(ctx, `UPDATE public.tasks SET revision = $3 WHERE project_id = $1 AND id = $2`, project, taskID, task.Revision)
		}
	}
	if err != nil {
		return ProjectTask{}, err
	}
	if err := lockTaskSkill(ctx, tx, definition); err != nil {
		return ProjectTask{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO public.task_revisions(project_id, task_id, revision, definition) VALUES ($1, $2, $3, $4)
	`, project, task.ID, task.Revision, definition); err != nil {
		return ProjectTask{}, err
	}
	if taskID == 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE public.tasks SET display_name=coalesce($3::jsonb#>>'{options,name}',''),remark=coalesce($3::jsonb#>>'{options,remark}',''),category=coalesce($3::jsonb#>>'{options,category}',''),model_chain=coalesce($3::jsonb#>'{options,chain}','[]'::jsonb),timeout_minutes=coalesce(($3::jsonb#>>'{options,timeout}')::int,0) WHERE project_id=$1 AND id=$2`, project, task.ID, definition); err != nil {
			return task, err
		}
		if err := request.complete(ctx, tx, task.ID); err != nil {
			return ProjectTask{}, err
		}
	}
	return task, nil
}

func scanProjectRun(row aegissScanner) (ProjectRun, error) {
	var run ProjectRun
	err := row.Scan(&run.ID, &run.ProjectID, &run.TaskID, &run.TaskRevision, &run.State, &run.Generation, &run.Revision, &run.LastSeq, &run.Mode, &run.Round, &run.Feedback, &run.More, &run.Workers)
	return run, err
}

const runFields = "id, project_id, task_id, task_revision, state, generation, revision, last_seq, run_mode,plan_round,feedback,more_work,worker_limit"

func (s *AegissStore) GetProjectRun(ctx context.Context, project, runID int64) (ProjectRun, error) {
	return scanProjectRun(s.pool.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id = $1 AND id = $2`, project, runID))
}

// CreateProjectRun pins an immutable task revision and the exact metadata of
// each input version. Event and outbox writes share the same transaction.
func (s *AegissStore) CreateProjectRun(ctx context.Context, project, task int64, revision int, key string) (ProjectRun, error) {
	return s.createProjectRun(ctx, project, task, revision, "execute", key)
}

func (s *AegissStore) CreateAutoProjectRun(ctx context.Context, project, task int64, revision int, key string) (ProjectRun, error) {
	return s.createProjectRun(ctx, project, task, revision, "auto", key)
}

func (s *AegissStore) createProjectRun(ctx context.Context, project, task int64, revision int, mode, key string) (ProjectRun, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ProjectRun{}, err
	}
	defer tx.Rollback()
	run, err := createProjectRunTx(ctx, tx, project, task, revision, mode, key)
	if err != nil {
		return ProjectRun{}, err
	}
	return run, tx.Commit()
}

func createProjectRunTx(ctx context.Context, tx *sql.Tx, project, task int64, revision int, mode, key string) (ProjectRun, error) {
	return createScopedRunTx(ctx, tx, project, task, revision, mode, key, "start-run:")
}

func createScopedRunTx(ctx context.Context, tx *sql.Tx, project, task int64, revision int, mode, key, scope string) (ProjectRun, error) {
	var taskState string
	var head int
	if err := tx.QueryRowContext(ctx, `SELECT state,revision FROM public.tasks WHERE project_id = $1 AND id = $2 FOR UPDATE`, project, task).Scan(&taskState, &head); err != nil {
		return ProjectRun{}, err
	}

	request := aegissRequest{project: &project, action: scope + strconv.FormatInt(task, 10), key: key, hash: sha256.Sum256([]byte(strconv.Itoa(revision)))}
	if mode != "execute" {
		request.hash = sha256.Sum256([]byte(mode + ":" + strconv.Itoa(revision)))
	}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return ProjectRun{}, err
	}
	if prior != 0 {
		return scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id = $1 AND id = $2`, project, prior))
	}
	if revision != head {
		return ProjectRun{}, ErrAegissStale
	}
	if taskState == "archived" {
		return ProjectRun{}, ErrAegissConflict
	}

	var definition json.RawMessage
	if err := tx.QueryRowContext(ctx, `
		SELECT definition FROM public.task_revisions WHERE project_id = $1 AND task_id = $2 AND revision = $3
	`, project, task, revision).Scan(&definition); err != nil {
		return ProjectRun{}, err
	}
	var inputs struct {
		Workers  int      `json:"workers"`
		Versions []string `json:"input_versions"`
	}
	if err := json.Unmarshal(definition, &inputs); err != nil {
		return ProjectRun{}, fmt.Errorf("read task inputs: %w", err)
	}
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `
		INSERT INTO public.runs(project_id, task_id, task_revision,run_mode,worker_limit) VALUES ($1, $2, $3,$4,coalesce((SELECT nullif(worker_override,0) FROM public.tasks WHERE project_id=$1 AND id=$2),nullif($5::smallint,0),2))
		RETURNING `+runFields, project, task, revision, mode, inputs.Workers))
	if err != nil {
		return ProjectRun{}, err
	}
	if err := checkRetiredTask(ctx, tx, run); err != nil {
		return run, err
	}
	if err := pinPlannerProfile(ctx, tx, run); err != nil {
		return run, err
	}
	for _, raw := range inputs.Versions {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return ProjectRun{}, ErrAegissConflict
		}
		result, err := tx.ExecContext(ctx, `
			INSERT INTO public.run_inputs(project_id, run_id, upload_id, snapshot)
			SELECT project_id, $2, id, jsonb_build_object('path',path,'sha256',sha256,'size_bytes',size_bytes)
			FROM public.uploads WHERE project_id = $1 AND id = $3
		`, project, run.ID, id)
		if err != nil {
			return ProjectRun{}, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return ProjectRun{}, err
		}
		if count != 1 {
			return ProjectRun{}, sql.ErrNoRows
		}
	}
	if mode == "auto" || mode == "objective" {
		var task struct{ Steps, Delegations []json.RawMessage }
		if json.Unmarshal(definition, &task) == nil && len(task.Steps)+len(task.Delegations) == 0 {
			if _, err := insertAgentSession(ctx, tx, run, 0, 0, "main", "main", "main", 0, sessionScope{Inputs: inputs.Versions}); err != nil {
				return ProjectRun{}, err
			}
		}
	}
	if err := appendRunEvent(ctx, tx, run, "run.created", map[string]string{"state": run.State, "mode": mode}); err != nil {
		return ProjectRun{}, err
	}
	if err := request.complete(ctx, tx, run.ID); err != nil {
		return ProjectRun{}, err
	}
	if taskState == "draft" {
		if _, err := tx.ExecContext(ctx, `UPDATE public.tasks SET state = 'active' WHERE project_id = $1 AND id = $2`, project, task); err != nil {
			return ProjectRun{}, err
		}
	}
	return run, nil
}

// StartAutoTask registers the frozen task and enqueues its first Run
// atomically. A retry can never start a later task revision.
func (s *AegissStore) StartAutoTask(ctx context.Context, project int64, definition json.RawMessage, key string) (ProjectRun, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ProjectRun{}, err
	}
	defer tx.Rollback()
	task, err := saveScopedTaskTx(ctx, tx, project, 0, 0, definition, key, "auto-task")
	if err != nil {
		return ProjectRun{}, err
	}
	run, err := createScopedRunTx(ctx, tx, project, task.ID, 1, "auto", key, "auto-first-run:")
	if err != nil {
		return ProjectRun{}, err
	}
	return run, tx.Commit()
}

type aegissRequest struct {
	project *int64
	action  string
	key     string
	hash    [32]byte
}

func (r aegissRequest) reserve(ctx context.Context, tx *sql.Tx) (int64, error) {
	if r.key == "" {
		return 0, ErrAegissConflict
	}
	var inserted bool
	err := tx.QueryRowContext(ctx, `
		INSERT INTO public.request_keys(project_id, account_id, action, key, request_hash)
		VALUES ($1, 1, $2, $3, $4) ON CONFLICT DO NOTHING RETURNING true
	`, r.project, r.action, r.key, r.hash[:]).Scan(&inserted)
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var id int64
	var hash []byte
	err = tx.QueryRowContext(ctx, `
		SELECT effect_id, request_hash FROM public.request_keys
		WHERE project_id IS NOT DISTINCT FROM $1 AND account_id = 1 AND action = $2 AND key = $3
	`, r.project, r.action, r.key).Scan(&id, &hash)
	if err == nil && !bytes.Equal(hash, r.hash[:]) {
		return 0, ErrAegissConflict
	}
	return id, err
}

func (r aegissRequest) complete(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE public.request_keys SET effect_id = $4
		WHERE project_id IS NOT DISTINCT FROM $1 AND account_id = 1 AND action = $2 AND key = $3
	`, r.project, r.action, r.key, id)
	return err
}
