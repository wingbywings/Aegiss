package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/wingbywings/Aegiss/internal/memory"
)

func (s *AegissStore) SetMemoryCurator(ctx context.Context, project int64, enabled bool) error {
	if _, err := s.GetProject(ctx, project); err != nil {
		return err
	}
	_, err := s.pool.ExecContext(ctx, `INSERT INTO public.memory_settings(project_id,curator_enabled) VALUES($1,$2)
		ON CONFLICT(project_id) DO UPDATE SET curator_enabled=EXCLUDED.curator_enabled`, project, enabled)
	return err
}

type CuratorObservation struct {
	Key string `json:"key"`
	memory.Content
}

func (s *AegissStore) CurateMemory(ctx context.Context,
	redactor func(context.Context, int64) (func(string) string, error),
	observe func(context.Context, int64, int64) (*CuratorObservation, error)) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var project, event, run int64
	var digest string
	var summary string
	err = tx.QueryRowContext(ctx, `SELECT s.project_id,e.id,e.run_id,p.digest,coalesce((
 SELECT left(c->>'reason',700) FROM jsonb_array_elements(p.evidence->'checks') c
 WHERE c->>'key'='goal:goal' AND c->>'passed'='true' LIMIT 1),'') FROM public.memory_settings s
		JOIN public.run_events e ON e.project_id=s.project_id AND e.kind='run.completed'
		JOIN public.runs r ON (r.project_id,r.id)=(e.project_id,e.run_id)
		JOIN LATERAL (SELECT digest,evidence FROM public.evidence_packages p WHERE (p.project_id,p.run_id)=(r.project_id,r.id)
			AND p.generation=r.generation AND p.program_passed AND p.judges_passed ORDER BY p.id DESC LIMIT 1) p ON true
		WHERE s.curator_enabled AND r.state='completed'
		AND NOT EXISTS(SELECT 1 FROM public.memory_curator_events done WHERE done.event_id=e.id)
		ORDER BY e.id LIMIT 1`).
		Scan(&project, &event, &run, &digest, &summary)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO public.memory_curator_events(event_id,project_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, event, project)
	if err != nil {
		return err
	}
	claimed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if claimed == 0 {
		return sql.ErrNoRows
	}
	if observe != nil {
		observation, err := observe(ctx, project, run)
		if err != nil {
			return err
		}
		if observation != nil {
			if err = proposeCuratedMemory(ctx, tx, project, run, digest, *observation); err != nil {
				return err
			}
		}
	}
	in := MemoryCreate{Key: "run/" + strconv.FormatInt(run, 10) + "/outcome", Content: memory.Content{
		Title: fmt.Sprintf("Verified completion of run %d", run), Text: fmt.Sprintf("Run %d completed with accepted independent evidence.", run),
		Class: "fact", Conditions: "Applies to this fixed run and its evidence package.",
	}}
	if summary != "" {
		in.Text += " " + summary
		in.Conditions = "Historical evidence from this completed run only. Recheck time-sensitive claims against current sources."
	}
	if redactor != nil {
		redact, err := redactor(ctx, project)
		if err != nil {
			return err
		}
		in.Title, in.Text, in.Conditions = redact(in.Title), redact(in.Text), redact(in.Conditions)
	}
	_, err = insertMemory(ctx, tx, project, in, "curator", &run, digest)
	if err != nil && !errors.Is(err, ErrAegissConflict) {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.memory_settings SET curator_after=greatest(curator_after,$2) WHERE project_id=$1`, project, event); err != nil {
		return err
	}
	return tx.Commit()
}

func proposeCuratedMemory(ctx context.Context, tx *sql.Tx, project, run int64, digest string, in CuratorObservation) error {
	current, err := scanMemory(tx.QueryRowContext(ctx, `SELECT `+memoryFields+memoryJoin+
		`WHERE m.project_id=$1 AND m.stable_key=$2 AND m.revision=v.revision FOR UPDATE OF m`, project, in.Key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	prepared, err := json.Marshal(in.Content)
	if err != nil {
		return err
	}
	existing, err := json.Marshal(current.Content)
	if err != nil || string(existing) == string(prepared) {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.memory_proposals(project_id,memory_id,base_revision,origin_revision,payload,source,source_run,source_digest)
		VALUES($1,$2,$3,$3,$4,'curator',$5,$6)`, project, current.ID, current.Revision, prepared, run, digest)
	return err
}

// ProjectMemoryFiles serializes publication per project around the DB
// watermark. A failed write leaves the version dirty and can be retried.
func (s *AegissStore) ProjectMemoryFiles(ctx context.Context, project int64, write func(int64, int64, []Memory) error) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if project > 0 {
		var exists int64
		if err = tx.QueryRowContext(ctx, `SELECT id FROM public.projects WHERE id=$1`, project).Scan(&exists); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.memory_settings(project_id) VALUES($1) ON CONFLICT DO NOTHING`, project); err != nil {
			return err
		}
	}
	var generation int64
	err = tx.QueryRowContext(ctx, `SELECT project_id,projection_revision FROM public.memory_settings
		WHERE ($1>0 AND project_id=$1) OR ($1=0 AND projection_revision>projected_revision)
		ORDER BY project_id LIMIT 1 FOR UPDATE SKIP LOCKED`, project).Scan(&project, &generation)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+memoryFields+memoryJoin+`
		WHERE m.project_id=$1 AND m.revision=v.revision ORDER BY m.id`, project)
	if err != nil {
		return err
	}
	items, err := collectMemoryRows(rows, scanMemory)
	if err != nil {
		return err
	}
	if err = write(project, generation, items); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.memory_settings SET projected_revision=$2 WHERE project_id=$1`, project, generation); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) MemoryContextExists(ctx context.Context, run ProjectRun) (bool, error) {
	var found bool
	err := s.pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.memory_contexts WHERE project_id=$1 AND run_id=$2 AND generation=$3)`,
		run.ProjectID, run.ID, run.Generation).Scan(&found)
	return found, err
}

func (s *AegissStore) PinMemoryContext(ctx context.Context, run ProjectRun, items []MemoryHit) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM public.runs WHERE project_id=$1 AND id=$2 AND generation=$3
		AND revision=$4 AND state='planning' AND plan_lease_until>clock_timestamp() FOR UPDATE`,
		run.ProjectID, run.ID, run.Generation, run.Revision).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO public.memory_contexts(project_id,run_id,generation) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`,
		run.ProjectID, run.ID, run.Generation)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return tx.Commit()
	}
	for i, item := range items {
		_, err = tx.ExecContext(ctx, `INSERT INTO public.memory_uses(project_id,run_id,generation,position,memory_id,revision)
			SELECT m.project_id,$2,$3,$4,m.id,v.revision `+memoryJoin+` WHERE m.project_id=$1 AND m.id=$5 AND v.revision=$6
			AND v.classification<>'counterexample' AND `+activeMemory, run.ProjectID, run.ID, run.Generation, i, item.ID, item.Revision)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *AegissStore) RunMemories(ctx context.Context, project, run, generation int64, active bool) ([]Memory, error) {
	filter := ""
	if active {
		filter = " AND " + activeMemory
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+memoryFields+memoryJoin+` JOIN public.memory_uses u
		ON (u.project_id,u.memory_id,u.revision)=(v.project_id,v.memory_id,v.revision)
		WHERE u.project_id=$1 AND u.run_id=$2 AND ($3=0 OR u.generation=$3)`+filter+
		` ORDER BY u.generation DESC,u.position LIMIT 100`, project, run, generation)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanMemory)
}

type MemoryUse struct {
	Run      int64 `json:"run_id,string"`
	Revision int   `json:"memory_revision"`
	Current  int   `json:"current_revision"`
}

func (s *AegissStore) MemoryImpacts(ctx context.Context, project, id, after int64, limit int) ([]MemoryUse, error) {
	if _, err := s.GetMemory(ctx, project, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT u.run_id,min(u.revision),m.revision FROM public.memory_uses u
		JOIN public.memories m ON (m.project_id,m.id)=(u.project_id,u.memory_id)
		WHERE u.project_id=$1 AND u.memory_id=$2 AND u.run_id>$3 GROUP BY u.run_id,m.revision ORDER BY u.run_id LIMIT $4`,
		project, id, after, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, func(row aegissScanner) (MemoryUse, error) {
		var use MemoryUse
		err := row.Scan(&use.Run, &use.Revision, &use.Current)
		return use, err
	})
}

func (s *AegissStore) RecheckMemoryRun(ctx context.Context, project, memoryID, source int64, expected int, key string) (ProjectRun, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ProjectRun{}, err
	}
	defer tx.Rollback()
	m, err := scanMemory(tx.QueryRowContext(ctx, memoryByID+` FOR SHARE OF m`, project, memoryID))
	if err != nil {
		return ProjectRun{}, err
	}
	request, err := memoryRequest(project, "memory-recheck:"+strconv.FormatInt(memoryID, 10), key, struct {
		Source   int64
		Revision int
	}{source, expected})
	if err != nil {
		return ProjectRun{}, err
	}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return ProjectRun{}, err
	}
	if prior != 0 {
		return scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id=$1 AND id=$2`, project, prior))
	}
	if m.Revision != expected {
		return ProjectRun{}, ErrAegissStale
	}
	if m.Conflicted || m.Retired || (m.ValidUntil != nil && !m.ValidUntil.After(time.Now())) {
		return ProjectRun{}, ErrAegissConflict
	}
	var previous int
	err = tx.QueryRowContext(ctx, `SELECT u.revision FROM public.memory_uses u
		WHERE u.project_id=$1 AND u.run_id=$2 AND u.memory_id=$3 AND u.revision<$4
		ORDER BY u.generation DESC LIMIT 1`, project, source, m.ID, m.Revision).Scan(&previous)
	if err != nil {
		return ProjectRun{}, err
	}
	parent, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs
		WHERE project_id=$1 AND id=$2 AND state IN ('completed','failed','cancelled','blocked') FOR SHARE`, project, source))
	if err != nil {
		return ProjectRun{}, err
	}
	if err := checkRetiredTask(ctx, tx, parent); err != nil {
		return ProjectRun{}, err
	}
	var external bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.run_attempts WHERE project_id=$1 AND run_id=$2 AND effect='external')`, project, source).Scan(&external)
	if err != nil {
		return ProjectRun{}, err
	}
	if external {
		return ProjectRun{}, ErrAegissConflict
	}
	// Rechecking an automatic run must enter the planner again so that it
	// pins the corrected memory revision instead of replaying a static plan.
	mode := "execute"
	if parent.Mode == "auto" {
		mode = "auto"
	}
	current, err := scanProjectRun(tx.QueryRowContext(ctx, `INSERT INTO public.runs(project_id,task_id,task_revision,run_mode,worker_limit)
		VALUES($1,$2,$3,$4,$5) RETURNING `+runFields, project, parent.TaskID, parent.TaskRevision, mode, parent.Workers))
	if err != nil {
		return current, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO public.run_inputs(project_id,run_id,upload_id,snapshot)
		SELECT project_id,$3,upload_id,snapshot FROM public.run_inputs WHERE project_id=$1 AND run_id=$2`, project, source, current.ID); err != nil {
		return current, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO public.memory_rechecks(project_id,run_id,source_run,memory_id,previous_revision,current_revision)
		VALUES($1,$2,$3,$4,$5,$6)`, project, current.ID, source, m.ID, previous, m.Revision); err != nil {
		return current, err
	}
	err = appendRunEvent(ctx, tx, current, "run.created", map[string]any{"state": current.State, "mode": "memory_recheck",
		"source_run_id": strconv.FormatInt(source, 10), "memory_id": strconv.FormatInt(m.ID, 10), "previous_revision": previous, "memory_revision": m.Revision})
	if err != nil {
		return current, err
	}
	if err = request.complete(ctx, tx, current.ID); err != nil {
		return current, err
	}
	return current, tx.Commit()
}

func (s *AegissStore) MemoryRecheckFocus(ctx context.Context, run ProjectRun) (*Memory, error) {
	m, err := scanMemory(s.pool.QueryRowContext(ctx, `SELECT `+memoryFields+memoryJoin+`
		JOIN public.memory_rechecks r ON (r.project_id,r.memory_id)=(m.project_id,m.id)
		WHERE r.project_id=$1 AND r.run_id=$2 AND `+activeMemory, run.ProjectID, run.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}
