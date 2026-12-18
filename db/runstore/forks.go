package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

type Fork struct {
	Parent     int64 `json:"parent_run_id,string"`
	Checkpoint int64 `json:"checkpoint_id,string"`
	Inherited  int   `json:"inherited_steps"`
}
type forkArtifact struct {
	Name           string `json:"name"`
	SHA256         string `json:"sha256"`
	Size           int64  `json:"size_bytes"`
	Step           string `json:"step_key"`
	StorageRun     int64  `json:"storage_run"`
	StorageAttempt int64  `json:"storage_attempt"`
}

func (s *AegissStore) ForkRun(ctx context.Context, project, parent, checkpoint int64, key string,
	verify func(RunArtifact) error) (ProjectRun, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ProjectRun{}, err
	}
	defer tx.Rollback()
	var source int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM public.runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, parent).Scan(&source); err != nil {
		return ProjectRun{}, err
	}
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT manifest FROM public.run_checkpoints WHERE project_id=$1 AND run_id=$2 AND id=$3`,
		project, parent, checkpoint).Scan(&raw)
	if err != nil {
		return ProjectRun{}, err
	}
	request := aegissRequest{project: &project, action: fmt.Sprintf("fork:%d", parent), key: key, hash: sha256.Sum256(raw)}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return ProjectRun{}, err
	}
	if prior != 0 {
		return scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id=$1 AND id=$2`, project, prior))
	}
	var frozen struct {
		Task      int64           `json:"task_id"`
		Revision  int             `json:"task_revision"`
		Steps     []taskplan.Step `json:"steps"`
		Complete  []string        `json:"complete"`
		Artifacts []forkArtifact  `json:"artifacts"`
	}
	if err := json.Unmarshal(raw, &frozen); err != nil {
		return ProjectRun{}, err
	}
	var definitionRaw []byte
	err = tx.QueryRowContext(ctx, `SELECT v.definition FROM public.task_revisions v JOIN public.tasks t ON (v.project_id,v.task_id)=(t.project_id,t.id)
		WHERE v.project_id=$1 AND v.task_id=$2 AND v.revision=$3 AND t.state<>'archived'`, project, frozen.Task, frozen.Revision).Scan(&definitionRaw)
	if err != nil {
		return ProjectRun{}, err
	}
	var def taskplan.Definition
	if err := json.Unmarshal(definitionRaw, &def); err != nil {
		return ProjectRun{}, err
	}
	steps, err := taskplan.ValidateCombined(def, frozen.Steps)
	if err != nil {
		return ProjectRun{}, ErrAegissConflict
	}
	if err := checkRestoredSkill(ctx, tx, def); err != nil {
		return ProjectRun{}, err
	}
	candidates := map[string][]forkArtifact{}
	for _, item := range frozen.Artifacts {
		if item.StorageRun > 0 && item.StorageAttempt > 0 {
			candidates[item.Step] = append(candidates[item.Step], item)
		}
	}
	inherited := map[string][]forkArtifact{}
	for _, step := range steps {
		files := candidates[step.Key]
		if !slices.Contains(frozen.Complete, step.Key) || len(files) != len(step.Outputs) {
			continue
		}
		for _, file := range files {
			if !slices.Contains(step.Outputs, file.Name) || verify(RunArtifact{Name: file.Name, SHA256: file.SHA256, Size: file.Size,
				StorageRun: file.StorageRun, StorageAttempt: file.StorageAttempt}) != nil {
				return ProjectRun{}, ErrAegissConflict
			}
		}
		inherited[step.Key] = files
	}
	// Keep only dependency-closed evidence from the checkpoint. A branch may
	// never reclaim an externally attempted step, including post-checkpoint work.
	for changed := true; changed; {
		changed = false
		for _, step := range steps {
			if _, ok := inherited[step.Key]; !ok {
				continue
			}
			for _, dependency := range step.After {
				if _, ok := inherited[dependency]; !ok {
					delete(inherited, step.Key)
					changed = true
					break
				}
			}
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT step_key,state FROM public.run_attempts
		WHERE project_id=$1 AND run_id=$2 AND effect='external'`, project, parent)
	if err != nil {
		return ProjectRun{}, err
	}
	external := map[string]bool{}
	for rows.Next() {
		var step, state string
		if err := rows.Scan(&step, &state); err != nil {
			rows.Close()
			return ProjectRun{}, err
		}
		external[step] = true
		if _, ok := inherited[step]; !ok || state == "running" || state == "unknown" {
			rows.Close()
			return ProjectRun{}, ErrAegissConflict
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ProjectRun{}, err
	}
	state := "running"
	if len(inherited) == len(steps) {
		state = "evaluating"
	}
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `INSERT INTO public.runs(project_id,task_id,task_revision,state,parent_checkpoint_id)
		VALUES($1,$2,$3,$4,$5) RETURNING `+runFields, project, frozen.Task, frozen.Revision, state, checkpoint))
	if err != nil {
		return run, err
	}
	if err := checkRetiredTask(ctx, tx, run); err != nil {
		return run, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.run_inputs(project_id,run_id,upload_id,snapshot)
		SELECT $1,$2,upload_id,snapshot FROM jsonb_to_recordset($3::jsonb->'inputs') AS i(upload_id bigint,snapshot jsonb)`, project, run.ID, raw)
	if err != nil {
		return run, err
	}
	if err := writeRunPlan(ctx, tx, run, steps); err != nil {
		return run, err
	}
	for _, step := range steps {
		files, ok := inherited[step.Key]
		if !ok {
			continue
		}
		effect := "file"
		if external[step.Key] {
			effect = "external"
		}
		var attempt int64
		err := tx.QueryRowContext(ctx, `INSERT INTO public.run_attempts(project_id,run_id,step_key,generation,number,state,lease_until,receipt,effect)
			VALUES($1,$2,$3,1,1,'succeeded',clock_timestamp(),jsonb_build_object('inherited',true,'checkpoint_id',$4::bigint),$5) RETURNING id`,
			project, run.ID, step.Key, checkpoint, effect).Scan(&attempt)
		if err != nil {
			return run, err
		}
		for _, file := range files {
			_, err := tx.ExecContext(ctx, `INSERT INTO public.run_artifacts(project_id,run_id,name,attempt_id,sha256,size_bytes,storage_run_id,storage_attempt_id)
				VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, project, run.ID, file.Name, attempt, file.SHA256, file.Size, file.StorageRun, file.StorageAttempt)
			if err != nil {
				return run, err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE public.run_steps SET state='succeeded' WHERE project_id=$1 AND run_id=$2 AND step_key=$3`,
			project, run.ID, step.Key); err != nil {
			return run, err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.run_forks(project_id,run_id,parent_run_id,checkpoint_id,inherited_steps)
		VALUES($1,$2,$3,$4,$5)`, project, run.ID, parent, checkpoint, len(inherited))
	if err != nil {
		return run, err
	}
	if err := appendRunEvent(ctx, tx, run, "run.created", map[string]any{"state": state, "parent_run_id": fmt.Sprint(parent),
		"checkpoint_id": fmt.Sprint(checkpoint), "inherited_steps": len(inherited)}); err != nil {
		return run, err
	}
	if err := request.complete(ctx, tx, run.ID); err != nil {
		return run, err
	}
	return run, tx.Commit()
}

func (s *AegissStore) ListForks(ctx context.Context, project, parent int64) ([]ProjectRun, error) {
	if _, err := s.GetProjectRun(ctx, project, parent); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id=$1 AND id IN (
		SELECT run_id FROM public.run_forks WHERE project_id=$1 AND parent_run_id=$2) ORDER BY id DESC LIMIT 100`, project, parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ProjectRun{}
	for rows.Next() {
		item, err := scanProjectRun(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) ParentFork(ctx context.Context, project, id int64) (*Fork, error) {
	var f Fork
	err := s.pool.QueryRowContext(ctx, `SELECT parent_run_id,checkpoint_id,inherited_steps FROM public.run_forks WHERE project_id=$1 AND run_id=$2`,
		project, id).Scan(&f.Parent, &f.Checkpoint, &f.Inherited)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &f, err
}
