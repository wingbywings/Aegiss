package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// Link only under the exploration lock. The first transaction supplies the
// original cause, even when a peer created its receipt earlier.
func (es *ExplorationStore) linkPause(ctx context.Context, tx *sql.Tx, revision, attempt int64, cause string) error {
	var key string
	err := tx.QueryRowContext(ctx, `INSERT INTO public.exploration_pauses AS p
 (exploration_id,revision,root_attempt,cause,entered_from_open)
 SELECT id,revision,nullif($3::bigint,0),$4,status='open' FROM public.explorations
 WHERE id=$1 AND revision=$2 AND status IN ('open','paused')
 ON CONFLICT(exploration_id,revision) WHERE resumed_at IS NULL
 DO UPDATE SET cause=p.cause RETURNING id::text`, es.expID, revision, attempt, cause).Scan(&key)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.exploration_interrupts SET pause_id=$3
 WHERE exploration_id=$1 AND revision=$2 AND kind IN ('pause','approval')
 AND pause_id IS NULL AND resumed_at IS NULL AND activity_id IS NULL`, es.expID, revision, key); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.exploration_attempts SET pause_id=$3
 WHERE exploration_id=$1 AND revision=$2 AND state='running' AND ($4::bigint=0 OR id=$4)`, es.expID, revision, key, attempt)
	return err
}

// PauseNoticeSnapshot reads the active event and its task in one statement.
// Reloading the ID after cancellation can attach a peer to a later incident.
func (es *ExplorationStore) PauseNoticeSnapshot(ctx context.Context) (*Exploration, string, error) {
	var e Exploration
	var id string
	err := es.store.pool.QueryRowContext(ctx, `SELECT e.id,e.revision,e.status,e.summary,e.goal,e.description,e.output_locale,coalesce(p.id::text,'')
 FROM public.explorations e LEFT JOIN public.exploration_pauses p
 ON p.exploration_id=e.id AND p.revision=e.revision AND p.resumed_at IS NULL
 WHERE e.id=$1 AND e.status='paused' AND e.summary=$2`, es.expID, UnconfirmedOperationSummary).Scan(&e.ID, &e.Revision, &e.Status, &e.Summary, &e.Goal, &e.Description, &e.OutputLocale, &id)
	if err == sql.ErrNoRows {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return &e, id, nil
}

func (es *ExplorationStore) ActivePauseID(ctx context.Context, revision int64) (string, error) {
	var key string
	err := es.store.pool.QueryRowContext(ctx, `SELECT id::text FROM public.exploration_pauses WHERE exploration_id=$1 AND revision=$2 AND resumed_at IS NULL`, es.expID, revision).Scan(&key)
	return key, err
}

type pauseContextKey struct{}

func WithCascadePause(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, pauseContextKey{}, id)
}

// The callback is local to the store instance. Only committed data generates
// invalidations. Subscribers always re-read their own authorized snapshot.
func (s *AegissStore) SetPauseNotifier(f func(int64)) { s.pauseNotify.Store(&f) }
func (es *ExplorationStore) notifyPause() {
	if f := es.store.pauseNotify.Load(); f != nil && *f != nil {
		(*f)(es.expID)
	}
}

func (es *ExplorationStore) RecordControl(ctx context.Context, when time.Time, actor, action string, intent, attempt int64, reason string, accepted bool) error {
	_, err := es.store.pool.ExecContext(ctx, `INSERT INTO public.exploration_control_audit
 (exploration_id,requested_at,actor,action,intent_id,attempt_id,reason,accepted)
 VALUES ($1,$2,$3,$4,nullif($5::bigint,0),nullif($6::bigint,0),nullif($7,''),$8)`, es.expID, when, actor, action, intent, attempt, reason, accepted)
	if err == nil {
		es.notifyPause()
	}
	return err
}

// Resource samples are observations, never evidence of the cause of a pause.
type PauseResource struct {
	At        time.Time `json:"at"`
	Container string    `json:"container,omitempty"`
	Started   string    `json:"started_at,omitempty"`
	Finished  string    `json:"finished_at,omitempty"`
	Memory    uint64    `json:"memory_limit,omitempty"`
	OOM       bool      `json:"oom_flag"`
	Exit      *int      `json:"exit_code,omitempty"`
	State     string    `json:"state"`
}

func (es *ExplorationStore) SavePauseResources(ctx context.Context, key string, samples []PauseResource) error {
	data, err := json.Marshal(samples)
	if err != nil {
		return err
	}
	result, err := es.store.pool.ExecContext(ctx, `UPDATE public.exploration_pauses SET resources=$3
 WHERE exploration_id=$1 AND id=$2 AND resumed_at IS NULL`, es.expID, key, data)
	if err == nil {
		if n, _ := result.RowsAffected(); n > 0 {
			es.notifyPause()
		}
	}
	return err
}
