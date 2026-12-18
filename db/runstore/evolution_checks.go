package runstore

import (
	"context"
	"encoding/json"
	"time"

	"github.com/wingbywings/Aegiss/internal/evolution"
)

type EvolutionCheck struct {
	ID         int64                 `json:"id,string"`
	Revision   int                   `json:"candidate_revision"`
	Verifier   string                `json:"verifier"`
	State      string                `json:"state"`
	Comparison *evolution.Comparison `json:"comparison,omitempty"`
	Digest     string                `json:"sha256,omitempty"`
	CreatedAt  time.Time             `json:"created_at"`
}

const evolutionCheckFields = `id,based_on,verifier,state,comparison,coalesce(digest,''),created_at`

func scanEvolutionCheck(row aegissScanner) (EvolutionCheck, error) {
	var check EvolutionCheck
	var raw []byte
	err := row.Scan(&check.ID, &check.Revision, &check.Verifier, &check.State, &raw, &check.Digest, &check.CreatedAt)
	if err == nil && raw != nil {
		check.Comparison = &evolution.Comparison{}
		err = json.Unmarshal(raw, check.Comparison)
	}
	return check, err
}

func (s *AegissStore) EvolutionChecks(ctx context.Context, project, id, after int64, limit int) ([]EvolutionCheck, error) {
	if _, err := s.GetEvolutionCandidate(ctx, project, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+evolutionCheckFields+` FROM public.evolution_checks
		WHERE project_id=$1 AND candidate_id=$2 AND id>$3 ORDER BY id LIMIT $4`, project, id, after, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanEvolutionCheck)
}
