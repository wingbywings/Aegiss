package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wingbywings/Aegiss/internal/objective"
)

type Objective struct {
	ID           int64               `json:"id,string"`
	Project      int64               `json:"project_id,string"`
	Task         int64               `json:"task_id,string"`
	TaskRevision int                 `json:"task_revision"`
	Name         string              `json:"name"`
	Revision     int                 `json:"revision"`
	State        string              `json:"state"`
	Kind         string              `json:"kind"`
	EventKind    string              `json:"event_kind,omitempty"`
	EventSource  string              `json:"event_source,omitempty"`
	Schedule     *objective.Schedule `json:"schedule,omitempty"`
	NextDue      *time.Time          `json:"next_due,omitempty"`
	Reason       string              `json:"reason,omitempty"`
	createdAt    time.Time
}

const objectiveFields = "id,project_id,task_id,task_revision,name,revision,state,kind,event_kind,event_source,schedule,next_due,reason,created_at"

func scanObjective(row aegissScanner) (Objective, error) {
	var item Objective
	var raw []byte
	err := row.Scan(&item.ID, &item.Project, &item.Task, &item.TaskRevision, &item.Name, &item.Revision, &item.State, &item.Kind,
		&item.EventKind, &item.EventSource, &raw, &item.NextDue, &item.Reason, &item.createdAt)
	if err == nil && len(raw) != 0 {
		err = json.Unmarshal(raw, &item.Schedule)
	}
	return item, err
}

func (s *AegissStore) CreateObjective(ctx context.Context, project int64, item Objective, key string) (Objective, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return item, err
	}
	defer tx.Rollback()
	body, err := json.Marshal(item)
	if err != nil {
		return item, err
	}
	request := aegissRequest{project: &project, action: "create-objective", key: key, hash: sha256.Sum256(body)}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return item, err
	}
	if prior != 0 {
		return scanObjective(tx.QueryRowContext(ctx, `SELECT `+objectiveFields+` FROM public.objectives WHERE project_id=$1 AND id=$2`, project, prior))
	}
	var head int
	var state string
	err = tx.QueryRowContext(ctx, `SELECT revision,state FROM public.tasks WHERE project_id=$1 AND id=$2 FOR SHARE`, project, item.Task).Scan(&head, &state)
	if err != nil {
		return item, err
	}
	if head != item.TaskRevision {
		return item, ErrAegissStale
	}
	if err := checkRetiredTask(ctx, tx, ProjectRun{ProjectID: project, TaskID: item.Task, TaskRevision: item.TaskRevision}); err != nil {
		return item, err
	}
	if state == "archived" || (item.EventKind == "file" && strings.HasPrefix(item.EventSource, "snapshot-local-file:")) {
		return item, ErrAegissConflict
	}
	var schedule []byte
	if item.Schedule != nil {
		schedule, err = json.Marshal(item.Schedule)
		if err != nil {
			return item, err
		}
	}
	var due *time.Time
	if item.Kind == "schedule" {
		now, err := dbClock(ctx, tx)
		if err != nil {
			return item, err
		}
		next, err := item.Schedule.Next(now)
		if errors.Is(err, objective.ErrFinished) {
			return item, ErrAegissConflict
		}
		if err != nil {
			return item, err
		}
		due = &next
	}
	result, err := scanObjective(tx.QueryRowContext(ctx, `INSERT INTO public.objectives(project_id,task_id,task_revision,name,kind,event_kind,event_source,schedule,next_due)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING `+objectiveFields,
		project, item.Task, item.TaskRevision, item.Name, item.Kind, item.EventKind, item.EventSource, schedule, due))
	if err != nil {
		return item, err
	}
	if err := request.complete(ctx, tx, result.ID); err != nil {
		return item, err
	}
	return result, tx.Commit()
}

func (s *AegissStore) GetObjective(ctx context.Context, project, id int64) (Objective, error) {
	return scanObjective(s.pool.QueryRowContext(ctx, `SELECT `+objectiveFields+` FROM public.objectives WHERE project_id=$1 AND id=$2`, project, id))
}

func (s *AegissStore) ListObjectives(ctx context.Context, project, after int64, limit int) ([]Objective, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+objectiveFields+` FROM public.objectives WHERE project_id=$1 AND id>$2 ORDER BY id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Objective{}
	for rows.Next() {
		item, err := scanObjective(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) ControlObjective(ctx context.Context, project, id int64, expected int, state string) (Objective, error) {
	item, err := scanObjective(s.pool.QueryRowContext(ctx, `UPDATE public.objectives SET state=$4,revision=revision+1,
		check_after=clock_timestamp(),reason='' WHERE project_id=$1 AND id=$2 AND revision=$3 AND state<>'closed'
		AND ($4='closed' OR reason<>'evaluator_retired')
		RETURNING `+objectiveFields, project, id, expected, state))
	if errors.Is(err, sql.ErrNoRows) {
		current, getErr := s.GetObjective(ctx, project, id)
		if getErr != nil {
			return item, getErr
		}
		if current.Revision == expected && current.Reason == "evaluator_retired" {
			return item, ErrAegissConflict
		}
		return item, ErrAegissStale
	}
	return item, err
}

type ProjectEvent struct {
	ID      int64  `json:"id,string"`
	Kind    string `json:"kind"`
	Source  string `json:"source"`
	Key     string `json:"event_id"`
	Version string `json:"version"`
}

func scanProjectEvent(row aegissScanner) (ProjectEvent, error) {
	var e ProjectEvent
	err := row.Scan(&e.ID, &e.Kind, &e.Source, &e.Key, &e.Version)
	return e, err
}

func writeProjectEvent(ctx context.Context, tx *sql.Tx, project int64, event ProjectEvent, lineage []int64) (ProjectEvent, error) {
	if lineage == nil {
		lineage = []int64{}
	}
	rawLineage, err := json.Marshal(lineage)
	if err != nil {
		return event, err
	}
	saved, err := scanProjectEvent(tx.QueryRowContext(ctx, `INSERT INTO public.project_events(project_id,kind,source,event_key,version,lineage)
		SELECT id,$2,$3,$4,$5,ARRAY(SELECT value::bigint FROM jsonb_array_elements_text($6::jsonb)) FROM public.projects WHERE id=$1 ON CONFLICT DO NOTHING RETURNING id,kind,source,event_key,version`,
		project, event.Kind, event.Source, event.Key, event.Version, rawLineage))
	if !errors.Is(err, sql.ErrNoRows) {
		return saved, err
	}
	saved, err = scanProjectEvent(tx.QueryRowContext(ctx, `SELECT id,kind,source,event_key,version FROM public.project_events
		WHERE project_id=$1 AND kind=$2 AND source=$3 AND event_key=$4`, project, event.Kind, event.Source, event.Key))
	if err == nil && saved.Version != event.Version {
		return saved, ErrAegissConflict
	}
	return saved, err
}

func (s *AegissStore) SubmitProjectEvent(ctx context.Context, project int64, event ProjectEvent) (ProjectEvent, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ProjectEvent{}, err
	}
	defer tx.Rollback()
	item, err := writeProjectEvent(ctx, tx, project, event, nil)
	if err != nil {
		return item, err
	}
	return item, tx.Commit()
}

type ObjectiveFire struct {
	ID    int64      `json:"id,string"`
	Key   string     `json:"key"`
	State string     `json:"state"`
	Slot  *time.Time `json:"slot,omitempty"`
	Event int64      `json:"event_id,string,omitempty"`
	Run   int64      `json:"run_id,string,omitempty"`
}

func (s *AegissStore) ObjectiveFires(ctx context.Context, project, id int64) ([]ObjectiveFire, error) {
	if _, err := s.GetObjective(ctx, project, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT id,fire_key,state,slot,coalesce(event_id,0),coalesce(run_id,0)
		FROM public.objective_fires WHERE project_id=$1 AND objective_id=$2 ORDER BY id DESC LIMIT 100`, project, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ObjectiveFire{}
	for rows.Next() {
		var item ObjectiveFire
		if err := rows.Scan(&item.ID, &item.Key, &item.State, &item.Slot, &item.Event, &item.Run); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) AdvanceObjective(ctx context.Context, now time.Time, project int64) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	item, err := scanObjective(tx.QueryRowContext(ctx, `SELECT `+objectiveFields+` FROM public.objectives o
		WHERE o.state='active' AND ($2=0 OR o.project_id=$2) AND o.check_after<=$1 AND (
			o.next_due<=$1 OR o.kind='event' AND EXISTS (
				SELECT 1 FROM public.project_events e WHERE (e.project_id,e.kind,e.source)=(o.project_id,o.event_kind,o.event_source)
					AND e.created_at>=o.created_at AND e.created_at<=$1 AND NOT EXISTS (
						SELECT 1 FROM public.objective_fires f WHERE f.project_id=o.project_id AND f.objective_id=o.id AND f.event_id=e.id))
			OR EXISTS(SELECT 1 FROM public.objective_fires f WHERE f.project_id=o.project_id AND f.objective_id=o.id AND f.state='pending')
		) ORDER BY o.check_after,o.id FOR UPDATE SKIP LOCKED LIMIT 1`, now, project))
	if err != nil {
		return err
	}
	if err := enqueueDue(ctx, tx, item, now); err != nil {
		return err
	}

	if item.Kind == "schedule" && item.Schedule.Misfire == "skip" && item.Schedule.EndDate == "" {
		if _, err := tx.ExecContext(ctx, `UPDATE public.objective_fires SET state='skipped'
			WHERE project_id=$1 AND objective_id=$2 AND state='pending' AND slot+$3*interval '1 minute'<=$4`,
			item.Project, item.ID, item.Schedule.WindowMinutes, now); err != nil {
			return err
		}
	}

	// A single date has no future window for pending fires to catch up in.
	if item.Schedule != nil && item.Schedule.Date != "" {
		start, err := item.Schedule.Next(time.Time{})
		if err != nil {
			return err
		}
		if !now.Before(item.Schedule.End(start)) {
			if _, err = tx.ExecContext(ctx, `UPDATE public.objective_fires SET state='skipped' WHERE project_id=$1 AND objective_id=$2 AND state='pending'`, item.Project, item.ID); err != nil {
				return err
			}
			return tx.Commit()
		}
	}
	var head int
	var taskState string
	if err := tx.QueryRowContext(ctx, `SELECT revision,state FROM public.tasks WHERE project_id=$1 AND id=$2 FOR UPDATE`, item.Project, item.Task).Scan(&head, &taskState); err != nil {
		return err
	}
	if head != item.TaskRevision || taskState == "archived" {
		_, err = tx.ExecContext(ctx, `UPDATE public.objectives SET state='blocked',revision=revision+1,reason='task_revision_changed'
			WHERE project_id=$1 AND id=$2`, item.Project, item.ID)
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	var first int64
	var busy bool
	err = tx.QueryRowContext(ctx, `SELECT coalesce((SELECT min(id) FROM public.objective_fires WHERE project_id=$1 AND objective_id=$2 AND state='pending'),0),
		EXISTS(SELECT 1 FROM public.runs WHERE project_id=$1 AND task_id=$3 AND
			state NOT IN ('completed','partial','failed','cancelled'))`, item.Project, item.ID, item.Task).Scan(&first, &busy)
	if err != nil {
		return err
	}
	if first == 0 || busy || (item.Schedule != nil && !item.Schedule.Open(now)) {
		_, err = tx.ExecContext(ctx, `UPDATE public.objectives SET check_after=$3 WHERE project_id=$1 AND id=$2`, item.Project, item.ID, now.Add(time.Second))
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	run, err := createProjectRunTx(ctx, tx, item.Project, item.Task, item.TaskRevision, "objective",
		fmt.Sprintf("objective:%d:%d", item.ID, first))
	if err != nil {
		return err
	}
	if item.Kind == "schedule" && item.Schedule.PauseAtEnd {
		start, err := item.Schedule.Next(now.Add(-24 * time.Hour))
		if item.Schedule.Date != "" {
			start, err = item.Schedule.Next(time.Time{})
		}
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE public.runs SET window_end=$3 WHERE project_id=$1 AND id=$2`, item.Project, run.ID, item.Schedule.End(start)); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.objective_runs(project_id,run_id,objective_id,lineage) VALUES($1,$2,$3,
		ARRAY(SELECT DISTINCT id FROM (SELECT $3::bigint id UNION ALL SELECT unnest(e.lineage)
		FROM public.objective_fires f JOIN public.project_events e ON (e.project_id,e.id)=(f.project_id,f.event_id)
		WHERE f.project_id=$1 AND f.objective_id=$3 AND f.state='pending') lineage ORDER BY id))`, item.Project, run.ID, item.ID)
	if err != nil {
		return err
	}
	query := `UPDATE public.objective_fires SET run_id=$3,state=CASE WHEN id=$4 THEN 'queued' ELSE 'merged' END
		WHERE project_id=$1 AND objective_id=$2 AND state='pending'`
	if item.Kind == "schedule" && item.Schedule.Misfire == "all" {
		query += ` AND id=$4`
	}
	if _, err := tx.ExecContext(ctx, query, item.Project, item.ID, run.ID, first); err != nil {
		return err
	}
	return tx.Commit()
}

func enqueueDue(ctx context.Context, tx *sql.Tx, item Objective, now time.Time) error {
	if item.Kind == "event" {
		_, err := tx.ExecContext(ctx, `INSERT INTO public.objective_fires(project_id,objective_id,fire_key,event_id,state)
			SELECT e.project_id,$2,'event:'||e.id,e.id,CASE WHEN $2=ANY(e.lineage) THEN 'skipped' ELSE 'pending' END
			FROM public.project_events e WHERE e.project_id=$1 AND e.kind=$3 AND e.source=$4 AND e.created_at BETWEEN $5 AND $6
				AND NOT EXISTS(SELECT 1 FROM public.objective_fires f WHERE f.project_id=e.project_id AND f.objective_id=$2 AND f.event_id=e.id)
			ORDER BY e.id LIMIT 100 ON CONFLICT DO NOTHING`, item.Project, item.ID, item.EventKind, item.EventSource, item.createdAt, now)
		return err
	}
	if item.NextDue == nil || item.NextDue.After(now) {
		return nil
	}
	slots := []time.Time{}
	next := *item.NextDue
	// Old schedules are bounded by a 31-day catch-up horizon. Store a skipped
	// marker before moving the cursor when the instance was down longer.
	if item.Schedule.Date == "" && next.Before(now.AddDate(0, 0, -31)) {
		cutoff := now.AddDate(0, 0, -31)
		_, err := tx.ExecContext(ctx, `INSERT INTO public.objective_fires(project_id,objective_id,fire_key,slot,state)
			VALUES($1,$2,$3,$4,'skipped') ON CONFLICT DO NOTHING`, item.Project, item.ID, "older-than:"+cutoff.UTC().Format(time.RFC3339), next)
		if err != nil {
			return err
		}
		next, err = item.Schedule.Next(cutoff)
		if err != nil {
			return err
		}
	}
	for !next.After(now) {
		slots = append(slots, next)
		var err error
		next, err = item.Schedule.Next(next)
		if errors.Is(err, objective.ErrFinished) {
			break
		}
		if err != nil {
			return err
		}
	}
	open := item.Schedule.Open(now)
	if len(slots) > 0 && item.Schedule.Misfire == "latest" {
		if _, err := tx.ExecContext(ctx, `UPDATE public.objective_fires SET state='skipped'
			WHERE project_id=$1 AND objective_id=$2 AND state='pending'`, item.Project, item.ID); err != nil {
			return err
		}
	}
	for i, slot := range slots {
		state := "pending"
		switch item.Schedule.Misfire {
		case "skip":
			if !open || !now.Before(item.Schedule.End(slot)) {
				state = "skipped"
			}
		case "latest":
			if i != len(slots)-1 {
				state = "skipped"
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO public.objective_fires(project_id,objective_id,fire_key,slot,state)
			VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, item.Project, item.ID, "slot:"+slot.UTC().Format(time.RFC3339), slot, state); err != nil {
			return err
		}
	}
	var due *time.Time
	if !next.IsZero() {
		due = &next
	}
	_, err := tx.ExecContext(ctx, `UPDATE public.objectives SET next_due=$3 WHERE project_id=$1 AND id=$2`, item.Project, item.ID, due)
	return err
}

func publishUpstreamCompletion(ctx context.Context, tx *sql.Tx, run ProjectRun) error {
	var lineage []int64
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT to_json(coalesce((SELECT lineage FROM public.objective_runs WHERE project_id=$1 AND run_id=$2),'{}'::bigint[]))`,
		run.ProjectID, run.ID).Scan(&raw)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &lineage); err != nil {
		return err
	}
	id := strconv.FormatInt(run.ID, 10)
	_, err = writeProjectEvent(ctx, tx, run.ProjectID, ProjectEvent{Kind: "upstream", Source: "task:" + strconv.FormatInt(run.TaskID, 10), Key: "run:" + id, Version: id}, lineage)
	return err
}
