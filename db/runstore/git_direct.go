package runstore

import (
	"context"
	"time"

	"github.com/wingbywings/Aegiss/internal/resource"
)

type GitDirectReceipt struct {
	ID         int64     `json:"id,string"`
	Path       string    `json:"path"`
	State      string    `json:"state"`
	Resolution string    `json:"resolution,omitempty"`
	Expected   string    `json:"base_sha256"`
	Candidate  string    `json:"candidate_sha256"`
	ExpiresAt  time.Time `json:"expires_at"`
	Restore    string    `json:"restore_point,omitempty"`
	token      string
	edit       resource.GitEdit
}

const gitDirectFields = "id,token,path,state,resolution,expires_at,base_mode,base_content,candidate_mode,candidate_content"

func scanGitDirect(row aegissScanner) (GitDirectReceipt, error) {
	var r GitDirectReceipt
	err := row.Scan(&r.ID, &r.token, &r.Path, &r.State, &r.Resolution, &r.ExpiresAt, &r.edit.Base.Mode, &r.edit.Base.Content,
		&r.edit.Candidate.Mode, &r.edit.Candidate.Content)
	if err != nil {
		return r, err
	}
	r.edit.Path = r.Path
	r.Expected = r.edit.Base.Digest()
	r.Candidate = r.edit.Candidate.Digest()
	if (r.State == "applied" && r.edit.Base.Mode != "") || r.State == "unknown" || r.State == "resolved" {
		r.Restore = resource.GitDirectRestorePoint(r.Path, r.token)
	}
	return r, nil
}

func (s *AegissStore) GetGitDirect(ctx context.Context, w GitWorkspace, id int64) (GitDirectReceipt, error) {
	return scanGitDirect(s.pool.QueryRowContext(ctx, `SELECT `+gitDirectFields+`
		FROM public.git_direct_writes WHERE project_id=$1 AND workspace_id=$2 AND id=$3`, w.ProjectID, w.ID, id))
}
