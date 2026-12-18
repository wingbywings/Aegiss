package runstore

import (
	"context"
	"encoding/json"
)

type AppChange struct {
	ID           int64           `json:"id,string"`
	AssessmentID int64           `json:"assessment_id,string"`
	WorkspaceID  int64           `json:"workspace_id,string"`
	Digest       string          `json:"selection_sha256"`
	Selection    json.RawMessage `json:"selection"`
	Verifier     string          `json:"verifier"`
	State        string          `json:"state"`
	Receipt      json.RawMessage `json:"receipt,omitempty"`
}

const appChangeFields = "id,assessment_id,workspace_id,selection_sha256,selection,verifier,state,coalesce(receipt,'null'::jsonb)"

func scanAppChange(row aegissScanner) (AppChange, error) {
	var c AppChange
	err := row.Scan(&c.ID, &c.AssessmentID, &c.WorkspaceID, &c.Digest, &c.Selection, &c.Verifier, &c.State, &c.Receipt)
	return c, err
}

func (s *AegissStore) GetAppChange(ctx context.Context, project, id int64) (AppChange, error) {
	return scanAppChange(s.pool.QueryRowContext(ctx, `SELECT `+appChangeFields+` FROM public.app_changes WHERE project_id=$1 AND id=$2`, project, id))
}

func (s *AegissStore) ListAppChanges(ctx context.Context, project, after int64, limit int) ([]AppChange, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+appChangeFields+` FROM public.app_changes
		WHERE project_id=$1 AND id>$2 ORDER BY id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []AppChange{}
	for rows.Next() {
		item, err := scanAppChange(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
