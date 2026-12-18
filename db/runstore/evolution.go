package runstore

import (
	"context"
	"encoding/json"
	"time"

	"github.com/wingbywings/Aegiss/internal/evolution"
)

type EvolutionDraft struct {
	SourceRun int64  `json:"source_run_id,string"`
	Parent    *int64 `json:"parent_id,omitempty,string"`
	evolution.Draft
}

type EvolutionCandidate struct {
	ID int64 `json:"id,string"`
	EvolutionDraft
	Revision         int       `json:"revision"`
	Digest           string    `json:"sha256"`
	SourceGeneration int64     `json:"source_generation"`
	SourceState      string    `json:"source_state"`
	SourceEvidence   string    `json:"source_evidence_sha256,omitempty"`
	State            string    `json:"state"`
	Blocked          string    `json:"quarantine_reason,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

const evolutionFields = `id,source_run,parent_id,definition,revision,digest,source_generation,source_state,source_evidence,state,quarantine_reason,created_at`
const evolutionByID = `SELECT ` + evolutionFields + ` FROM public.evolution_candidates WHERE project_id=$1 AND id=$2`

func scanEvolution(row aegissScanner) (EvolutionCandidate, error) {
	var entry EvolutionCandidate
	var raw []byte
	err := row.Scan(&entry.ID, &entry.SourceRun, &entry.Parent, &raw, &entry.Revision, &entry.Digest, &entry.SourceGeneration,
		&entry.SourceState, &entry.SourceEvidence, &entry.State, &entry.Blocked, &entry.CreatedAt)
	if err == nil {
		err = json.Unmarshal(raw, &entry.Draft)
	}
	return entry, err
}

func (s *AegissStore) GetEvolutionCandidate(ctx context.Context, project, id int64) (EvolutionCandidate, error) {
	return scanEvolution(s.pool.QueryRowContext(ctx, evolutionByID, project, id))
}

func (s *AegissStore) ListEvolutionCandidates(ctx context.Context, project, after int64, limit int) ([]EvolutionCandidate, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+evolutionFields+` FROM public.evolution_candidates
		WHERE project_id=$1 AND id>$2 ORDER BY id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanEvolution)
}
