package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/wingbywings/Aegiss/internal/experiment"
)

type ExperimentDataset struct {
	ID        int64     `json:"id,string"`
	Kind      string    `json:"kind"`
	Digest    string    `json:"sha256"`
	CreatedAt time.Time `json:"created_at"`
}

const datasetFields = "id,kind,digest,created_at"

func scanExperimentDataset(row aegissScanner) (ExperimentDataset, error) {
	var d ExperimentDataset
	err := row.Scan(&d.ID, &d.Kind, &d.Digest, &d.CreatedAt)
	return d, err
}

func (s *AegissStore) DevelopmentSnapshot(ctx context.Context, project, id int64) ([]byte, error) {
	var body []byte
	err := s.pool.QueryRowContext(ctx, `SELECT content FROM public.experiment_datasets WHERE project_id=$1 AND id=$2 AND kind='development'`, project, id).Scan(&body)
	return body, err
}

func (s *AegissStore) ListExperimentDatasets(ctx context.Context, project, after int64, limit int) ([]ExperimentDataset, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+datasetFields+` FROM public.experiment_datasets WHERE project_id=$1 AND id>$2 ORDER BY id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	return scanExperimentRows(rows, scanExperimentDataset)
}

type ExperimentDefinition struct {
	Title         string              `json:"title"`
	Hypothesis    string              `json:"hypothesis"`
	DevelopmentID int64               `json:"development_id,string"`
	HoldoutID     int64               `json:"holdout_id,string"`
	Protocol      experiment.Protocol `json:"protocol"`
	Baseline      experiment.Strategy `json:"baseline"`
}

type Experiment struct {
	ID int64 `json:"id,string"`
	ExperimentDefinition
	Template          string    `json:"template"`
	Verifier          string    `json:"verifier"`
	Revision          int       `json:"revision"`
	BaselineRevision  int       `json:"baseline_revision"`
	DevelopmentSHA256 string    `json:"development_sha256"`
	HoldoutSHA256     string    `json:"holdout_sha256"`
	Stopped           bool      `json:"stopped"`
	CreatedAt         time.Time `json:"created_at"`
}

const experimentFields = `e.id,e.title,e.hypothesis,e.development_id,e.holdout_id,e.protocol,b.strategy,e.template,e.verifier,
	e.revision,e.baseline_revision,d.digest,h.digest,e.stopped,e.created_at`
const experimentSelect = `SELECT ` + experimentFields + ` FROM public.experiments e
	JOIN public.experiment_baselines b ON (b.project_id,b.experiment_id,b.revision)=(e.project_id,e.id,e.baseline_revision)
	JOIN public.experiment_datasets d ON (d.project_id,d.id)=(e.project_id,e.development_id)
	JOIN public.experiment_datasets h ON (h.project_id,h.id)=(e.project_id,e.holdout_id)`
const experimentByID = experimentSelect + ` WHERE e.project_id=$1 AND e.id=$2`

func scanExperiment(row aegissScanner) (Experiment, error) {
	var e Experiment
	var protocol, baseline []byte
	err := row.Scan(&e.ID, &e.Title, &e.Hypothesis, &e.DevelopmentID, &e.HoldoutID, &protocol, &baseline, &e.Template, &e.Verifier,
		&e.Revision, &e.BaselineRevision, &e.DevelopmentSHA256, &e.HoldoutSHA256, &e.Stopped, &e.CreatedAt)
	if err != nil {
		return e, err
	}
	return e, errors.Join(json.Unmarshal(protocol, &e.Protocol), json.Unmarshal(baseline, &e.Baseline))
}

func scanExperimentRows[T any](rows *sql.Rows, scan func(aegissScanner) (T, error)) ([]T, error) {
	defer rows.Close()
	items := []T{}
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) GetExperiment(ctx context.Context, project, id int64) (Experiment, error) {
	return scanExperiment(s.pool.QueryRowContext(ctx, experimentByID, project, id))
}

func (s *AegissStore) ListExperiments(ctx context.Context, project, after int64, limit int) ([]Experiment, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, experimentSelect+` WHERE e.project_id=$1 AND e.id>$2 ORDER BY e.id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	return scanExperimentRows(rows, scanExperiment)
}

type ExperimentCandidate struct {
	Hypothesis string              `json:"hypothesis"`
	Candidate  experiment.Strategy `json:"candidate"`
}

type ExperimentTrial struct {
	ID               int64               `json:"id,string"`
	BaselineRevision int                 `json:"baseline_revision"`
	Baseline         experiment.Strategy `json:"baseline"`
	ExperimentCandidate
	ReplayOf    *int64              `json:"replay_of,omitempty,string"`
	State       string              `json:"state"`
	Verdict     *experiment.Verdict `json:"verdict,omitempty"`
	Digest      string              `json:"verdict_sha256,omitempty"`
	Reproduced  *bool               `json:"reproduced,omitempty"`
	Reason      string              `json:"reason,omitempty"`
	CreatedAt   time.Time           `json:"created_at"`
	CompletedAt *time.Time          `json:"completed_at,omitempty"`
}

const trialSelect = `SELECT t.id,t.baseline_revision,b.strategy,t.hypothesis,t.candidate,t.replay_of,t.state,
	t.verdict,coalesce(t.verdict_digest,''),t.reproduced,t.reason,t.created_at,t.completed_at FROM public.experiment_trials t
	JOIN public.experiment_baselines b ON (b.project_id,b.experiment_id,b.revision)=(t.project_id,t.experiment_id,t.baseline_revision)`
const trialByID = trialSelect + ` WHERE t.project_id=$1 AND t.experiment_id=$2 AND t.id=$3`

func scanExperimentTrial(row aegissScanner) (ExperimentTrial, error) {
	var t ExperimentTrial
	var baseline, candidate, verdict []byte
	err := row.Scan(&t.ID, &t.BaselineRevision, &baseline, &t.Hypothesis, &candidate, &t.ReplayOf, &t.State, &verdict, &t.Digest, &t.Reproduced, &t.Reason, &t.CreatedAt, &t.CompletedAt)
	if err != nil {
		return t, err
	}
	if verdict != nil {
		t.Verdict = &experiment.Verdict{}
		if err := json.Unmarshal(verdict, t.Verdict); err != nil {
			return t, err
		}
	}
	return t, errors.Join(json.Unmarshal(baseline, &t.Baseline), json.Unmarshal(candidate, &t.Candidate))
}

func (s *AegissStore) GetExperimentTrial(ctx context.Context, project, id, trial int64) (ExperimentTrial, error) {
	return scanExperimentTrial(s.pool.QueryRowContext(ctx, trialByID, project, id, trial))
}

func (s *AegissStore) ListExperimentTrials(ctx context.Context, project, id, after int64, limit int) ([]ExperimentTrial, error) {
	if _, err := s.GetExperiment(ctx, project, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, trialSelect+` WHERE t.project_id=$1 AND t.experiment_id=$2 AND t.id>$3 ORDER BY t.id LIMIT $4`, project, id, after, limit)
	if err != nil {
		return nil, err
	}
	return scanExperimentRows(rows, scanExperimentTrial)
}
