package runstore

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/wingbywings/Aegiss/internal/evolution"
)

type EvolutionPublication struct {
	ID       int64              `json:"id,string"`
	Kind     string             `json:"kind"`
	Workflow evolution.Workflow `json:"workflow"`
}

func scanEvolutionPublication(row aegissScanner) (EvolutionPublication, error) {
	var item EvolutionPublication
	var raw []byte
	err := row.Scan(&item.ID, &item.Kind, &raw)
	if err == nil {
		err = json.Unmarshal(raw, &item.Workflow)
	}
	return item, err
}

func (s *AegissStore) EvolutionPublications(ctx context.Context, after int64, limit int) ([]EvolutionPublication, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT id,kind,workflow FROM public.evolution_publications
		WHERE id>$1 AND NOT revoked ORDER BY id LIMIT $2`, after, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanEvolutionPublication)
}

type EvolutionBinding struct {
	ID          int64              `json:"id,string"`
	Key         string             `json:"key"`
	Kind        string             `json:"kind"`
	Workflow    evolution.Workflow `json:"workflow"`
	Revision    int                `json:"revision"`
	Revoked     bool               `json:"revoked"`
	Local       *int64             `json:"candidate_id,omitempty,string"`
	Publication *int64             `json:"publication_id,omitempty,string"`
}

const evolutionBindingFields = `id,stable_key,kind,workflow,revision,revoked,local_candidate,publication_id`
const evolutionBindingByID = `SELECT ` + evolutionBindingFields + ` FROM public.evolution_bindings WHERE project_id=$1 AND id=$2`

func scanEvolutionBinding(row aegissScanner) (EvolutionBinding, error) {
	var item EvolutionBinding
	var raw []byte
	err := row.Scan(&item.ID, &item.Key, &item.Kind, &raw, &item.Revision, &item.Revoked, &item.Local, &item.Publication)
	if err == nil {
		err = json.Unmarshal(raw, &item.Workflow)
	}
	return item, err
}

func (s *AegissStore) EvolutionBindings(ctx context.Context, project, after int64, limit int) ([]EvolutionBinding, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+evolutionBindingFields+` FROM public.evolution_bindings
		WHERE project_id=$1 AND id>$2 ORDER BY id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanEvolutionBinding)
}

// Historical app and evolution tasks are readable, but cannot be rerun via
// ordinary task starts, forks, or checkpoint replay.
func checkRetiredTask(ctx context.Context, tx *sql.Tx, run ProjectRun) error {
	var retired bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.evolution_task_bindings WHERE project_id=$1 AND task_id=$2)
 OR EXISTS(SELECT 1 FROM public.task_revisions WHERE project_id=$1 AND task_id=$2 AND revision=$3 AND jsonb_typeof(definition->'app_target')='object')`, run.ProjectID, run.TaskID, run.TaskRevision).Scan(&retired)
	if err != nil {
		return err
	}
	if retired {
		return ErrAegissConflict
	}
	return nil
}

func (s *AegissStore) EvolutionBindingImpact(ctx context.Context, project, id, after int64, limit int) ([]ProjectRun, error) {
	if _, err := scanEvolutionBinding(s.pool.QueryRowContext(ctx, evolutionBindingByID, project, id)); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id=$1 AND id>$3 AND id IN
		(SELECT run_id FROM public.evolution_binding_runs WHERE project_id=$1 AND binding_id=$2)
		ORDER BY id LIMIT $4`, project, id, after, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanProjectRun)
}
