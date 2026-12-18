package runstore

import (
	"context"
	"database/sql"
	"time"

	"github.com/wingbywings/Aegiss/internal/resource"
)

type GitWorkspace struct {
	ID           int64     `json:"id,string"`
	ProjectID    int64     `json:"project_id,string"`
	BaseRevision string    `json:"base_revision"`
	CreatedAt    time.Time `json:"created_at"`
}

const gitWorkspaceFields = "id,project_id,base_revision,created_at"

func scanGitWorkspace(row aegissScanner) (GitWorkspace, error) {
	var w GitWorkspace
	err := row.Scan(&w.ID, &w.ProjectID, &w.BaseRevision, &w.CreatedAt)
	return w, err
}

func (s *AegissStore) GetGitWorkspace(ctx context.Context, project, id int64) (GitWorkspace, error) {
	return scanGitWorkspace(s.pool.QueryRowContext(ctx, `SELECT `+gitWorkspaceFields+`
		FROM public.git_workspaces WHERE project_id=$1 AND id=$2`, project, id))
}

func (s *AegissStore) ListGitWorkspaces(ctx context.Context, project, after int64, limit int) ([]GitWorkspace, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+gitWorkspaceFields+`
		FROM public.git_workspaces WHERE project_id=$1 AND id>$2 ORDER BY id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []GitWorkspace{}
	for rows.Next() {
		item, err := scanGitWorkspace(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

const gitEditFields = "path,base_mode,base_content,candidate_mode,candidate_content"

func scanGitEdit(row aegissScanner) (resource.GitEdit, error) {
	var e resource.GitEdit
	err := row.Scan(&e.Path, &e.Base.Mode, &e.Base.Content, &e.Candidate.Mode, &e.Candidate.Content)
	return e, err
}

func (s *AegissStore) ListGitEdits(ctx context.Context, workspace GitWorkspace) ([]resource.GitEdit, error) {
	return listGitEdits(ctx, s.pool, workspace)
}

func listGitEdits(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, workspace GitWorkspace) ([]resource.GitEdit, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+gitEditFields+`
		FROM public.git_workspace_files WHERE project_id=$1 AND workspace_id=$2 ORDER BY path`, workspace.ProjectID, workspace.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var edits []resource.GitEdit
	for rows.Next() {
		edit, err := scanGitEdit(rows)
		if err != nil {
			return nil, err
		}
		edits = append(edits, edit)
	}
	return edits, rows.Err()
}
