package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

type executionKey struct{}
type executionStamp struct{ revision, attempt int64 }

// A planner round or worker claim retains its original identity through model retries.
func WithExecution(ctx context.Context, revision, attempt int64) context.Context {
	return context.WithValue(ctx, executionKey{}, executionStamp{revision, attempt})
}
func ExecutionRevision(ctx context.Context) int64 {
	v, _ := ctx.Value(executionKey{}).(executionStamp)
	return v.revision
}
func ExecutionAttempt(ctx context.Context) int64 {
	v, _ := ctx.Value(executionKey{}).(executionStamp)
	return v.attempt
}

type ArtifactUnpin struct {
	ProjectID, ArtifactID int64
	RemoveDependency      bool
}

type ExplorationEdit struct {
	ExpectedStatus    string
	Unpin             *ArtifactUnpin
	Artifacts         []ArtifactChange
	Expected          int64
	Files             *TaskFileBatch
	Goal, Description *string
	Restart           bool
	Workers           int
	Goals, Hints      []string
	Constraints       []ConstraintEdit
}
type ConstraintEdit struct {
	Mode string `json:"mode"`
	Rule string `json:"rule"`
}
type EditResult struct {
	Task                      *Exploration
	Goals, Hints, Constraints []int64
	PreviousStatus            string
	Replaced                  bool
}

// Lock the same parent row as ProveGoal and final settlement. No runtime can
// observe a reopened task with only part of the requested changes applied.
func (s *AegissStore) ReviseExploration(ctx context.Context, id int64, in ExplorationEdit) (EditResult, error) {
	var out EditResult
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	e, err := scanExploration(tx.QueryRowContext(ctx, `SELECT `+expCols+progressCols+` FROM public.explorations WHERE id=$1 FOR UPDATE`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrExplorationNotFound
	}
	if err != nil {
		return out, err
	}
	out.PreviousStatus = e.Status
	if (in.Expected != 0 && e.Revision != in.Expected) || (in.ExpectedStatus != "" && e.Status != in.ExpectedStatus) {
		return out, ErrAegissStale
	}
	if (in.Artifacts != nil || in.Unpin != nil) && (in.Expected < 1 || in.Restart || in.Goal != nil || in.Description != nil || in.Workers != 0 || len(in.Goals)+len(in.Hints)+len(in.Constraints) > 0) {
		return out, ErrDependencyInvalid
	}
	var deps, copies []TaskDependency
	if u := in.Unpin; u != nil {
		if u.ProjectID != e.ProjectID {
			return out, ErrExplorationNotFound
		}
		if u.ArtifactID < 1 || in.Artifacts != nil || in.Files != nil {
			return out, ErrDependencyInvalid
		}
		index := slices.IndexFunc(e.Dependencies, func(d TaskDependency) bool { return d.ArtifactID == u.ArtifactID })
		// A plain pin is a preference. Removing a live input is a revision and
		// must be explicitly confirmed. Closed task manifests stay historical.
		if index < 0 || (e.Status != "open" && e.Status != "paused") {
			if u.RemoveDependency && index >= 0 {
				return out, ErrAegissStale
			}
			if err = unpinArtifact(ctx, tx, e, u.ArtifactID); err != nil {
				return out, err
			}
			out.Task = e
			return out, tx.Commit()
		}
		if !u.RemoveDependency {
			return out, ErrAegissStale
		}
		deps = slices.Delete(slices.Clone(e.Dependencies), index, index+1)
	}
	closed := e.Status != "open" && e.Status != "paused"
	if !in.Restart && closed {
		if len(in.Artifacts) == 0 {
			return out, ErrAegissStale
		}
		// Ended tasks still have a writable workspace. Never reopen them or
		// change the inputs that produced their historical result.
		for _, item := range in.Artifacts {
			if item.Dependency || !item.Import || item.Inherit || item.Latest {
				return out, ErrAegissStale
			}
		}
	}
	if in.Workers != 0 || in.Restart {
		if err = checkPeriodEdit(ctx, tx, id, in.Workers, in.Restart); err != nil {
			return out, err
		}
	}
	if in.Artifacts != nil {
		var changed bool
		deps, copies, changed, err = planArtifactChanges(ctx, tx, e, in.Artifacts, in.Files)
		if err != nil {
			return out, err
		}
		if !changed {
			out.Task = e
			return out, nil
		}
		if closed {
			if err = installArtifactCopies(ctx, tx, e, copies, in.Files); err != nil {
				return out, err
			}
			out.Task = e
			return out, tx.Commit()
		}
	}
	goal, desc := e.Goal, e.Description
	if in.Goal != nil {
		goal = utf8Clean(strings.TrimSpace(*in.Goal))
		if goal == "" {
			return out, errors.New("goal required")
		}
	}
	if in.Description != nil {
		desc = utf8Clean(*in.Description)
	}
	if in.Workers != 0 {
		e.MaxWorkers = in.Workers
	}
	if in.Restart {
		if err = recordInterruptResume(ctx, tx, id, e.Revision); err != nil {
			return out, err
		}
		e.Status = "open"
	}
	out.Replaced = goal != e.Goal || desc != e.Description || len(in.Constraints) > 0 || in.Files != nil || in.Unpin != nil
	if out.Replaced {
		if err = archiveRevision(ctx, tx, id); err != nil {
			return out, err
		}
		e.Revision++
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.explorations SET revision=$2,goal=$3,description=$4,status=$5,max_workers=$6,
 summary=CASE WHEN $7 OR $8 THEN '' ELSE summary END,
 deadline_unix=CASE WHEN $7 AND status IN ('cancelled','failed','achieved') AND deadline_unix<=extract(epoch FROM now()) THEN 0 ELSE deadline_unix END,
 updated_at=now() WHERE id=$1`, id, e.Revision, goal, desc, e.Status, e.MaxWorkers, in.Restart, out.Replaced)
	if err != nil {
		return out, err
	}
	if out.Replaced {
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.exploration_nodes(exploration_id,revision,kind,state,origin,payload)
  VALUES($1,$2,'fact','origin','system',jsonb_build_object('summary',$3::text))`, id, e.Revision, goal); err != nil {
			return out, err
		}
		// Retain explicitly required checks, even when a planner replaces its subgoals.
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.exploration_nodes(exploration_id,revision,kind,state,origin,payload)
  SELECT exploration_id,$2,'goal','open',origin,(payload-'resolution'-'confirmed'-'pending_confirmation'-'rework_requested')||CASE WHEN payload ? 'root_requirement' THEN jsonb_build_object('summary',$3::text) ELSE '{}'::jsonb END FROM public.exploration_nodes
  WHERE exploration_id=$1 AND revision=$2::bigint-1 AND kind='goal' AND (payload ? 'acceptance' OR origin IN ('human','user','mainagent','auto'))`, id, e.Revision, goal); err != nil {
			return out, err
		}
	}
	if in.Unpin != nil {
		if err = unpinArtifact(ctx, tx, e, in.Unpin.ArtifactID); err != nil {
			return out, err
		}
	}
	if in.Artifacts != nil || in.Unpin != nil {
		if err = saveTaskInputs(ctx, tx, e, deps, copies, in.Files); err != nil {
			return out, err
		}
	} else if in.Files != nil {
		if err = in.Files.install(ctx, tx, id); err != nil {
			return out, err
		}
	}
	for _, c := range in.Constraints {
		var cid int64
		err = tx.QueryRowContext(ctx, `INSERT INTO public.task_constraints(exploration_id,mode,rule) VALUES($1,$2,$3) RETURNING id`, id, c.Mode, strings.TrimSpace(c.Rule)).Scan(&cid)
		if err != nil {
			return out, err
		}
		out.Constraints = append(out.Constraints, cid)
	}
	for _, group := range []struct {
		kind, state string
		items       []string
		ids         *[]int64
	}{{"goal", "open", in.Goals, &out.Goals}, {"hint", "active", in.Hints, &out.Hints}} {
		for _, v := range group.items {
			var node int64
			err = tx.QueryRowContext(ctx, `INSERT INTO public.exploration_nodes(exploration_id,revision,kind,state,origin,payload)
    SELECT id,revision,$2,$3,'mainagent',jsonb_build_object('summary',$4::text) FROM public.explorations
    WHERE id=$1 AND ($2<>'goal' OR (status='open' AND (deadline_unix=0 OR deadline_unix>extract(epoch FROM now())))) RETURNING id`, id, group.kind, group.state, strings.TrimSpace(v)).Scan(&node)
			if err != nil {
				return out, err
			}
			*group.ids = append(*group.ids, node)
		}
	}
	if out.Replaced || len(out.Goals) > 0 {
		if err = freezeRequirements(ctx, tx, id, out.Replaced, out.Goals...); err != nil {
			return out, err
		}
	}
	out.Task, err = scanExploration(tx.QueryRowContext(ctx, `SELECT `+expCols+progressCols+` FROM public.explorations WHERE id=$1`, id))
	if err != nil {
		return out, err
	}
	err = tx.Commit()
	if err == nil && in.Restart {
		s.ExplorationGraph(id).notifyPause()
	}
	return out, err
}

func archiveRevision(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO public.exploration_revisions(exploration_id,revision,goal,description,inputs,constraints)
 SELECT id,revision,goal,description,
 jsonb_build_object('dependencies',e.dependencies,'artifact_imports',e.artifact_imports,'artifacts',ARRAY(SELECT artifact_id FROM public.domain_references WHERE exploration_id=e.id AND unpinned_at IS NULL),
 'uploads',ARRAY(SELECT id FROM public.task_activities WHERE exploration_id=e.id AND kind='attachments')),
 coalesce((SELECT jsonb_agg(to_jsonb(c)) FROM public.task_constraints c WHERE c.exploration_id=e.id),'[]'::jsonb)
 FROM public.explorations e WHERE id=$1`, id)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.exploration_attempts SET state='superseded',finished_at=clock_timestamp() WHERE exploration_id=$1 AND state='running'`, id)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.exploration_nodes SET state='stopped',completed_at=now(),blocked_reason='superseded' WHERE exploration_id=$1 AND kind='intent' AND state IN ('open','running','paused')`, id)
	return err
}

// archiveRunRevision snapshots a finished in-place execution revision before
// starting the next revision on the same exploration row and workspace.
func archiveRunRevision(ctx context.Context, tx *sql.Tx, id int64, fireID sql.NullInt64, triggerReason string, startedAt sql.NullTime) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO public.exploration_revisions(
 exploration_id,revision,goal,description,inputs,constraints,
 run_archived,run_fire_id,status,summary,handoff,trigger_reason,started_at,finished_at)
 SELECT id,revision,goal,description,
 jsonb_build_object('dependencies',e.dependencies,'artifact_imports',e.artifact_imports,'artifacts',ARRAY(SELECT artifact_id FROM public.domain_references WHERE exploration_id=e.id AND unpinned_at IS NULL),
 'uploads',ARRAY(SELECT id FROM public.task_activities WHERE exploration_id=e.id AND kind='attachments')),
 coalesce((SELECT jsonb_agg(to_jsonb(c)) FROM public.task_constraints c WHERE c.exploration_id=e.id),'[]'::jsonb),
 true,$2,e.status,e.summary,e.handoff,$3,coalesce($4,e.created_at),e.updated_at
 FROM public.explorations e WHERE id=$1`, id, fireID, triggerReason, startedAt)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.exploration_attempts SET state='superseded',finished_at=clock_timestamp() WHERE exploration_id=$1 AND state='running'`, id)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.exploration_nodes SET state='stopped',completed_at=now(),blocked_reason='superseded' WHERE exploration_id=$1 AND kind='intent' AND state IN ('open','running','paused')`, id)
	return err
}

func (s *AegissStore) OpenExplorationsAfter(ctx context.Context, after int64) ([]*Exploration, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT `+expCols+progressCols+` FROM public.explorations WHERE status='open' AND id>$1 ORDER BY id LIMIT 64`, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var page []*Exploration
	for rows.Next() {
		e, err := scanExploration(rows)
		if err != nil {
			return nil, err
		}
		page = append(page, e)
	}
	return page, rows.Err()
}

// RevisionHistory returns bounded, read-only historical graphs without exposing
// the mutable workspace or embedding delivered file bytes in JSON.
func (es *ExplorationStore) RevisionHistory(ctx context.Context, before int64) ([]json.RawMessage, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT to_jsonb(r)||jsonb_build_object(
 'nodes',(SELECT jsonb_agg(to_jsonb(n) ORDER BY n.id) FROM public.exploration_nodes n WHERE n.exploration_id=r.exploration_id AND n.revision=r.revision),
 'edges',(SELECT jsonb_agg(to_jsonb(e)) FROM public.exploration_edges e JOIN public.exploration_nodes n ON n.id=e.src_id WHERE e.exploration_id=r.exploration_id AND n.revision=r.revision))
 FROM public.exploration_revisions r WHERE exploration_id=$1 AND ($2::bigint=0 OR revision<$2) ORDER BY revision DESC LIMIT 10`, es.expID, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []json.RawMessage{}
	for rows.Next() {
		var item json.RawMessage
		if err = rows.Scan(&item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (es *ExplorationStore) DeliveryList(ctx context.Context) ([]json.RawMessage, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT jsonb_build_object(
		'revision', d.revision,
		'goal_id', d.goal_id,
		'goal_summary', COALESCE(g.payload->>'summary', ''),
		'fact_id', d.fact_id,
		'name', d.name,
		'sha256', d.digest,
		'size_bytes', octet_length(d.content),
		'created_at', d.created_at
	) FROM public.exploration_deliveries d
	LEFT JOIN public.exploration_nodes g ON g.id = d.goal_id
	WHERE d.exploration_id=$1
	ORDER BY d.revision DESC, d.created_at DESC, d.goal_id ASC, d.fact_id DESC`, es.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []json.RawMessage{}
	for rows.Next() {
		var item json.RawMessage
		if err = rows.Scan(&item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
