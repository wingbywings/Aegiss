package runstore

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"
)

type SourceChange struct {
	ID            int64           `json:"id,string"`
	Workspace     int64           `json:"workspace_id,string"`
	Base          string          `json:"base_revision"`
	Verifier      string          `json:"verifier"`
	Hypothesis    string          `json:"hypothesis"`
	Restore       string          `json:"rollback"`
	PatchDigest   string          `json:"patch_sha256"`
	State         string          `json:"state"`
	Revision      int             `json:"revision"`
	Receipt       json.RawMessage `json:"receipt,omitempty"`
	ReceiptDigest string          `json:"receipt_sha256,omitempty"`
	ApprovedAt    *time.Time      `json:"approved_at,omitempty"`
	Created       time.Time       `json:"created_at"`
}

const sourceChangeFields = "id,workspace_id,base_revision,verifier,hypothesis,rollback,patch_digest,state,revision,receipt,coalesce(receipt_digest,''),approved_at,created_at"
const sourceChangeByID = `SELECT ` + sourceChangeFields + ` FROM public.source_changes WHERE project_id=$1 AND id=$2`

func scanSourceChange(row aegissScanner) (SourceChange, error) {
	var c SourceChange
	var receipt []byte
	err := row.Scan(&c.ID, &c.Workspace, &c.Base, &c.Verifier, &c.Hypothesis, &c.Restore, &c.PatchDigest, &c.State, &c.Revision, &receipt, &c.ReceiptDigest, &c.ApprovedAt, &c.Created)
	c.Receipt = receipt
	return c, err
}

func (s *AegissStore) SourceChanges(ctx context.Context, project, after int64, limit int) ([]SourceChange, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+sourceChangeFields+` FROM public.source_changes WHERE project_id=$1 AND id>$2 ORDER BY id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanSourceChange)
}

func (s *AegissStore) SourcePatch(ctx context.Context, project, id int64, release bool) ([]byte, string, error) {
	c, err := scanSourceChange(s.pool.QueryRowContext(ctx, sourceChangeByID, project, id))
	if err != nil {
		return nil, "", err
	}
	if release && c.State != "approved" {
		return nil, "", ErrAegissConflict
	}
	var patch []byte
	err = s.pool.QueryRowContext(ctx, `SELECT patch FROM public.source_changes WHERE project_id=$1 AND id=$2`, project, id).Scan(&patch)
	if err == nil && fmt.Sprintf("%x", sha256.Sum256(patch)) != c.PatchDigest {
		err = ErrAegissConflict
	}
	return patch, c.PatchDigest, err
}
