package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type taskEventInput struct {
	ID                int64           `json:"id"`
	ExtensionID       int64           `json:"extension_id"`
	ExtensionRevision int64           `json:"extension_revision"`
	Topic             string          `json:"topic"`
	Payload           json.RawMessage `json:"payload"`
}

func checkEventSubscription(ctx context.Context, tx *sql.Tx, project int64, c TriggerConfig) error {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM public.domain_extensions
 WHERE project_id=$1 AND id=$2 AND enabled AND topic=$3 FOR SHARE`, project, c.ExtensionID, c.Topic).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrResearch
	}
	if err != nil {
		return err
	}
	return nil
}

// The caller owns the authenticated extension lock. Acquire matching triggers
// in ID order before checking the last admitted event. Skipped events do not
// restart the interval, so a noisy sender cannot postpone a run indefinitely.
func enqueueExtensionEvent(ctx context.Context, tx *sql.Tx, project, extension, event int64, topic string, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM public.workbench_triggers
 WHERE project_id=$1 AND kind='event' AND enabled AND (config->>'extension_id')::bigint=$2
 AND config->>'topic'=$3 ORDER BY id FOR UPDATE`, project, extension, topic)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		_, err = tx.ExecContext(ctx, `
 WITH admission AS (
    SELECT t.*,EXISTS (
       SELECT FROM public.research_fires f WHERE f.project_id=t.project_id AND f.trigger_id=t.id
       AND f.extension_event_id IS NOT NULL AND f.reason<>'rate_limited'
       AND f.created_at>$4::timestamptz-make_interval(secs=>(t.config->>'min_seconds')::integer)
    ) AS throttled
    FROM public.workbench_triggers t WHERE t.project_id=$1 AND t.id=$2
 )
 INSERT INTO public.research_fires(project_id,trigger_id,plan_revision,config,extension_event_id,event_key,state,reason,created_at)
 SELECT project_id,id,revision,config,$3,'event:'||$3::bigint::text,
 CASE WHEN throttled THEN 'skipped' ELSE 'waiting' END,
 CASE WHEN throttled THEN 'rate_limited' ELSE 'event' END,$4
 FROM admission ON CONFLICT(trigger_id,event_key) DO NOTHING`, project, id, event, now)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *AegissStore) PendingExtensionFires(ctx context.Context) ([][2]int64, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT project_id,id FROM public.research_fires
 WHERE extension_event_id IS NOT NULL AND state='waiting' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]int64
	for rows.Next() {
		var pair [2]int64
		if err = rows.Scan(&pair[0], &pair[1]); err != nil {
			return nil, err
		}
		out = append(out, pair)
	}
	return out, rows.Err()
}

// Acquire the source before its subscription and receipt. Revocation takes
// these same locks, so either the change wins or this run is already admitted.
func (s *AegissStore) DispatchExtensionFire(ctx context.Context, project, id int64, now time.Time, batch *TaskFileBatch) (ResearchFire, error) {
	var f ResearchFire
	var in taskEventInput
	var trigger, root, revision, generation int64
	var enabled bool
	var topic string
	var expiry time.Time
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return f, err
	}
	defer tx.Rollback()
	// Read the immutable owner first. Root cleanup takes the task lock
	// before deleting a subscription, so acquire it before the trigger lock.
	err = tx.QueryRowContext(ctx, `SELECT t.root_id FROM public.research_fires f
 JOIN public.workbench_triggers t ON t.project_id=f.project_id AND t.id=f.trigger_id
 WHERE f.project_id=$1 AND f.id=$2 AND f.extension_event_id IS NOT NULL`, project, id).Scan(&root)
	if err != nil {
		return f, err
	}
	if err = lockTaskRoot(ctx, tx, project, root); err != nil {
		return f, err
	}
	err = tx.QueryRowContext(ctx, `SELECT f.trigger_id,e.id,e.extension_id,e.extension_revision,e.topic,e.payload,e.expires_at,
 d.enabled,d.revision,d.topic FROM public.research_fires f
 JOIN public.extension_events e ON e.project_id=f.project_id AND e.id=f.extension_event_id
 JOIN public.domain_extensions d ON d.project_id=e.project_id AND d.id=e.extension_id
 WHERE f.project_id=$1 AND f.id=$2 AND f.trigger_id IS NOT NULL FOR SHARE OF d,e`, project, id).
		Scan(&trigger, &in.ID, &in.ExtensionID, &in.ExtensionRevision, &in.Topic, &in.Payload, &expiry, &enabled, &generation, &topic)
	if err != nil {
		return f, err
	}
	t, err := scanTaskTrigger(tx.QueryRowContext(ctx, `SELECT `+taskTriggerCols+` FROM public.workbench_triggers
 WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, trigger))
	if err != nil {
		return f, err
	}
	err = tx.QueryRowContext(ctx, `SELECT id,coalesce(exploration_id,0),state,reason,plan_revision FROM public.research_fires
 WHERE project_id=$1 AND id=$2 AND trigger_id=$3 AND extension_event_id=$4 FOR UPDATE`, project, id, trigger, in.ID).
		Scan(&f.ID, &f.Task, &f.State, &f.Reason, &revision)
	if err != nil {
		return f, err
	}
	if f.State != "waiting" || f.Task != 0 {
		f.Replay = true
		return f, nil
	}
	reason := ""
	switch {
	case !enabled || generation != in.ExtensionRevision || topic != in.Topic:
		reason = "extension_revoked"
	case !t.Enabled || t.Revision != revision || t.Config.Kind != "event" || t.Config.ExtensionID != in.ExtensionID || t.Config.Topic != in.Topic:
		reason = "subscription_changed"
	case !now.Before(expiry):
		reason = "event_expired"
	}
	if reason != "" {
		f.State, f.Reason = "skipped", reason
		if _, err = tx.ExecContext(ctx, `UPDATE public.research_fires SET state='skipped',reason=$2 WHERE id=$1`, id, reason); err != nil {
			return f, err
		}
		return f, tx.Commit()
	}
	if t.Root != root {
		return f, ErrResearchConflict
	}
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('research:'||$1::text,0))`, fmt.Sprint(project)); err != nil {
		return f, err
	}
	f, err = t.admit(ctx, tx, f, now, false, "", batch, &in)
	if err != nil {
		return f, err
	}
	return f, tx.Commit()
}
