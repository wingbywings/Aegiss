package runstore

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

type Checkpoint struct {
	ID          int64     `json:"id,string"`
	ProjectID   int64     `json:"project_id,string"`
	RunID       int64     `json:"run_id,string"`
	RunRevision int64     `json:"run_revision"`
	EventSeq    int64     `json:"event_seq"`
	CreatedAt   time.Time `json:"created_at"`
}

const checkpointFields = "id,project_id,run_id,run_revision,event_seq,created_at"

func scanCheckpoint(row aegissScanner) (Checkpoint, error) {
	var c Checkpoint
	err := row.Scan(&c.ID, &c.ProjectID, &c.RunID, &c.RunRevision, &c.EventSeq, &c.CreatedAt)
	return c, err
}

// CreateRunCheckpoint freezes a scoped run's plan, input references, and
// outcome references at a single event watermark.
func (s *AegissStore) CreateRunCheckpoint(ctx context.Context, project, id, revision int64, key string) (Checkpoint, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return Checkpoint{}, err
	}
	defer tx.Rollback()
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id))
	if err != nil {
		return Checkpoint{}, err
	}
	request := aegissRequest{project: &project, action: fmt.Sprintf("checkpoint:%d", id), key: key, hash: sha256.Sum256([]byte(strconv.FormatInt(revision, 10)))}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return Checkpoint{}, err
	}
	if prior != 0 {
		return scanCheckpoint(tx.QueryRowContext(ctx, `SELECT `+checkpointFields+` FROM public.run_checkpoints WHERE project_id=$1 AND run_id=$2 AND id=$3`, project, id, prior))
	}
	if run.Revision != revision {
		return Checkpoint{}, ErrAegissStale
	}
	checkpoint, err := scanCheckpoint(tx.QueryRowContext(ctx, `INSERT INTO public.run_checkpoints (project_id,run_id,run_revision,event_seq,manifest)
  SELECT $1,$2,$3,$4,jsonb_build_object(
   'task_id',$5::bigint,'task_revision',$6::integer,'generation',$7::bigint,'state',$8::text,
   'steps',(SELECT coalesce(jsonb_agg(spec ORDER BY position),'[]'::jsonb) FROM public.run_steps WHERE project_id=$1 AND run_id=$2 AND NOT retired),
   'inputs',(SELECT coalesce(jsonb_agg(jsonb_build_object('upload_id',upload_id,'snapshot',snapshot) ORDER BY upload_id),'[]'::jsonb)
    FROM public.run_inputs WHERE project_id=$1 AND run_id=$2),
   'artifacts',(SELECT coalesce(jsonb_agg(jsonb_build_object('name',a.name,'sha256',a.sha256,'size_bytes',a.size_bytes,
      'attempt_id',a.attempt_id,'step_key',t.step_key,'storage_run',coalesce(a.storage_run_id,a.run_id),
      'storage_attempt',coalesce(a.storage_attempt_id,a.attempt_id)) ORDER BY a.name),'[]'::jsonb)
    FROM public.run_artifacts a JOIN public.run_attempts t ON (t.project_id,t.run_id,t.id)=(a.project_id,a.run_id,a.attempt_id)
    WHERE a.project_id=$1 AND a.run_id=$2),
   'complete',(SELECT coalesce(jsonb_agg(step_key),'[]'::jsonb) FROM public.run_steps WHERE project_id=$1 AND run_id=$2 AND NOT retired AND state='succeeded'),
   'file_only',NOT EXISTS(SELECT 1 FROM public.run_attempts WHERE project_id=$1 AND run_id=$2 AND effect <> 'file'))
  RETURNING `+checkpointFields, project, id, revision, run.LastSeq, run.TaskID, run.TaskRevision, run.Generation, run.State))
	if err != nil {
		return Checkpoint{}, err
	}
	if err := tx.QueryRowContext(ctx, `UPDATE public.runs SET last_seq=last_seq+1 WHERE project_id=$1 AND id=$2 RETURNING last_seq`, project, id).Scan(&run.LastSeq); err != nil {
		return Checkpoint{}, err
	}
	if err := appendRunEvent(ctx, tx, run, "run.checkpoint_created", map[string]string{"checkpoint_id": fmt.Sprint(checkpoint.ID)}); err != nil {
		return Checkpoint{}, err
	}
	if err := request.complete(ctx, tx, checkpoint.ID); err != nil {
		return Checkpoint{}, err
	}
	return checkpoint, tx.Commit()
}

func (s *AegissStore) ListRunCheckpoints(ctx context.Context, project, run, after int64, limit int) ([]Checkpoint, error) {
	if _, err := s.GetProjectRun(ctx, project, run); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+checkpointFields+` FROM public.run_checkpoints WHERE project_id=$1 AND run_id=$2 AND id>$3 ORDER BY id LIMIT $4`, project, run, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Checkpoint{}
	for rows.Next() {
		c, err := scanCheckpoint(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, c)
	}
	return items, rows.Err()
}

// ReplayCheckpoint starts a new file-only run from frozen inputs and a
// resolved plan. Derived outputs are recomputed and independently verified.
func (s *AegissStore) ReplayCheckpoint(ctx context.Context, project, source, id int64, key string) (ProjectRun, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ProjectRun{}, err
	}
	defer tx.Rollback()
	var parent int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM public.runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, source).Scan(&parent); err != nil {
		return ProjectRun{}, err
	}

	var manifest []byte
	if err := tx.QueryRowContext(ctx, `SELECT manifest FROM public.run_checkpoints WHERE project_id=$1 AND run_id=$2 AND id=$3`, project, source, id).Scan(&manifest); err != nil {
		return ProjectRun{}, err
	}
	var snapshot struct {
		TaskID   int64           `json:"task_id"`
		Revision int             `json:"task_revision"`
		FileOnly bool            `json:"file_only"`
		Steps    []taskplan.Step `json:"steps"`
	}
	if err := json.Unmarshal(manifest, &snapshot); err != nil {
		return ProjectRun{}, err
	}
	if !snapshot.FileOnly || len(snapshot.Steps) == 0 {
		return ProjectRun{}, ErrAegissConflict
	}
	var task json.RawMessage
	if err := tx.QueryRowContext(ctx, `SELECT v.definition FROM public.tasks t JOIN public.task_revisions v
  ON (v.project_id,v.task_id)=(t.project_id,t.id) WHERE t.project_id=$1 AND t.id=$2 AND v.revision=$3 AND t.state<>'archived'
  FOR SHARE OF t`, project, snapshot.TaskID, snapshot.Revision).Scan(&task); err != nil {
		return ProjectRun{}, err
	}
	var definition taskplan.Definition
	if err := json.Unmarshal(task, &definition); err != nil {
		return ProjectRun{}, err
	}
	steps, err := taskplan.ValidateCombined(definition, snapshot.Steps)
	if err != nil {
		return ProjectRun{}, err
	}
	request := aegissRequest{project: &project, action: fmt.Sprintf("replay-checkpoint:%d", id), key: key, hash: sha256.Sum256(manifest)}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return ProjectRun{}, err
	}
	if prior != 0 {
		return scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id=$1 AND id=$2`, project, prior))
	}
	var external bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.run_attempts WHERE project_id=$1 AND run_id=$2 AND effect<>'file')`,
		project, source).Scan(&external); err != nil {
		return ProjectRun{}, err
	}
	if external {
		return ProjectRun{}, ErrAegissConflict
	}

	if err := checkRestoredSkill(ctx, tx, definition); err != nil {
		return ProjectRun{}, err
	}
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `INSERT INTO public.runs(project_id,task_id,task_revision,state,parent_checkpoint_id)
  VALUES ($1,$2,$3,'running',$4) RETURNING `+runFields, project, snapshot.TaskID, snapshot.Revision, id))
	if err != nil {
		return ProjectRun{}, err
	}
	if err := checkRetiredTask(ctx, tx, run); err != nil {
		return run, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO public.run_inputs(project_id,run_id,upload_id,snapshot)
  SELECT $1,$2,upload_id,snapshot FROM jsonb_to_recordset($3::jsonb->'inputs') AS i(upload_id bigint,snapshot jsonb)`, project, run.ID, manifest); err != nil {
		return ProjectRun{}, err
	}
	if err := writeRunPlan(ctx, tx, run, steps); err != nil {
		return ProjectRun{}, err
	}
	if err := appendRunEvent(ctx, tx, run, "run.created", map[string]string{"state": run.State, "checkpoint_id": fmt.Sprint(id)}); err != nil {
		return ProjectRun{}, err
	}
	if err := request.complete(ctx, tx, run.ID); err != nil {
		return ProjectRun{}, err
	}
	return run, tx.Commit()
}
