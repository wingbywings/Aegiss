package runstore

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type Takeover struct {
	ID       int64      `json:"id,string"`
	Reason   string     `json:"reason"`
	Expires  time.Time  `json:"expires_at"`
	Released *time.Time `json:"released_at,omitempty"`
	Mine     bool       `json:"mine"`
	holder   []byte
}

const takeoverFields = "id,reason,expires_at,released_at,holder"

func scanTakeover(row aegissScanner, holder []byte) (Takeover, error) {
	var item Takeover
	err := row.Scan(&item.ID, &item.Reason, &item.Expires, &item.Released, &item.holder)
	item.Mine = subtle.ConstantTimeCompare(item.holder, holder) == 1
	return item, err
}

func (s *AegissStore) CurrentTakeover(ctx context.Context, project, run int64, holder []byte) (*Takeover, error) {
	if _, err := s.GetProjectRun(ctx, project, run); err != nil {
		return nil, err
	}
	item, err := scanTakeover(s.pool.QueryRowContext(ctx, `SELECT `+takeoverFields+` FROM public.run_takeovers
		WHERE project_id=$1 AND run_id=$2 AND released_at IS NULL AND expires_at>clock_timestamp()`, project, run), holder)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &item, err
}

func activeTakeover(ctx context.Context, tx *sql.Tx, run ProjectRun) (bool, error) {
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.run_takeovers WHERE project_id=$1 AND run_id=$2
		AND released_at IS NULL AND expires_at>clock_timestamp()) OR EXISTS(SELECT 1 FROM public.device_operations WHERE project_id=$1 AND run_id=$2 AND status IN ('executing','unknown'))`, run.ProjectID, run.ID).Scan(&active)
	return active, err
}

func (s *AegissStore) AcquireTakeover(ctx context.Context, project, id, revision int64, holder []byte, reason, key string) (Takeover, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return Takeover{}, err
	}
	defer tx.Rollback()
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id))
	if err != nil {
		return Takeover{}, err
	}
	raw, err := json.Marshal([]any{revision, holder, reason})
	if err != nil {
		return Takeover{}, err
	}
	req := aegissRequest{project: &project, action: fmt.Sprintf("takeover:%d", id), key: key, hash: sha256.Sum256(raw)}
	prior, err := req.reserve(ctx, tx)
	if err != nil {
		return Takeover{}, err
	}
	if prior != 0 {
		return scanTakeover(tx.QueryRowContext(ctx, `SELECT `+takeoverFields+` FROM public.run_takeovers WHERE project_id=$1 AND run_id=$2 AND id=$3`,
			project, id, prior), holder)
	}
	if run.Revision != revision {
		return Takeover{}, ErrAegissStale
	}
	if run.State != "paused" {
		return Takeover{}, ErrAegissConflict
	}
	var unresolved bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.run_attempts WHERE project_id=$1 AND run_id=$2 AND
		(state='running' OR (state='unknown' AND effect='external'))) OR EXISTS(SELECT 1 FROM public.device_operations WHERE project_id=$1 AND run_id=$2 AND status IN ('executing','unknown'))`, project, id).Scan(&unresolved)
	if err != nil {
		return Takeover{}, err
	}
	if unresolved {
		return Takeover{}, ErrAegissConflict
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.run_takeovers SET released_at=clock_timestamp() WHERE project_id=$1 AND run_id=$2
		AND released_at IS NULL AND expires_at<=clock_timestamp()`, project, id); err != nil {
		return Takeover{}, err
	}
	item, err := scanTakeover(tx.QueryRowContext(ctx, `INSERT INTO public.run_takeovers(project_id,run_id,holder,reason,expires_at)
		VALUES($1,$2,$3,$4,clock_timestamp()+interval '15 minutes') ON CONFLICT DO NOTHING RETURNING `+takeoverFields, project, id, holder, reason), holder)
	if errors.Is(err, sql.ErrNoRows) {
		return Takeover{}, ErrAegissConflict
	}
	if err != nil {
		return Takeover{}, err
	}
	if _, err := transitionRun(ctx, tx, run, "paused", "run.taken_over", map[string]string{"takeover_id": fmt.Sprint(item.ID)}); err != nil {
		return Takeover{}, err
	}
	if err := req.complete(ctx, tx, item.ID); err != nil {
		return Takeover{}, err
	}
	return item, tx.Commit()
}

func (s *AegissStore) ReleaseTakeover(ctx context.Context, project, id, takeover int64, holder []byte) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id))
	if err != nil {
		return err
	}
	item, err := scanTakeover(tx.QueryRowContext(ctx, `SELECT `+takeoverFields+` FROM public.run_takeovers WHERE project_id=$1 AND run_id=$2 AND id=$3`,
		project, id, takeover), holder)
	if err != nil {
		return err
	}
	if !item.Mine {
		return ErrControlDenied
	}
	if item.Released != nil {
		return nil
	}
	if pending, err := deviceBusy(ctx, tx, run); err != nil {
		return err
	} else if pending {
		return ErrAegissConflict
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.run_takeovers SET released_at=clock_timestamp() WHERE project_id=$1 AND run_id=$2 AND id=$3`,
		project, id, takeover); err != nil {
		return err
	}
	if _, err := transitionRun(ctx, tx, run, run.State, "run.takeover_released", map[string]string{"takeover_id": fmt.Sprint(takeover)}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) AddTakeoverInput(ctx context.Context, project, id, takeover int64, holder []byte, body string) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+` FROM public.runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id))
	if err != nil {
		return err
	}
	var owns bool
	err = tx.QueryRowContext(ctx, `SELECT holder=$4 AND released_at IS NULL AND expires_at>clock_timestamp()
		FROM public.run_takeovers WHERE project_id=$1 AND run_id=$2 AND id=$3`, project, id, takeover, holder).Scan(&owns)
	if err != nil {
		return err
	}
	if !owns || run.State != "paused" {
		return ErrControlDenied
	}
	hash := sha256.Sum256([]byte(body))
	changed, err := tx.ExecContext(ctx, `INSERT INTO public.takeover_inputs(project_id,run_id,takeover_id,input_hash,body)
		VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, project, id, takeover, hash[:], body)
	if err != nil {
		return err
	}
	if rows, _ := changed.RowsAffected(); rows == 0 {
		return nil
	}
	if _, err := transitionRun(ctx, tx, run, "paused", "run.takeover_input", map[string]string{"takeover_id": fmt.Sprint(takeover)}); err != nil {
		return err
	}
	return tx.Commit()
}

type TakeoverInput struct {
	ID    int64     `json:"id,string"`
	Lease int64     `json:"lease_id,string"`
	Body  string    `json:"text"`
	At    time.Time `json:"created_at"`
}

func (s *AegissStore) ListTakeoverInputs(ctx context.Context, project, run int64) ([]TakeoverInput, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT id,takeover_id,body,created_at FROM public.takeover_inputs
		WHERE project_id=$1 AND run_id=$2 ORDER BY id DESC LIMIT 100`, project, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []TakeoverInput{}
	for rows.Next() {
		var item TakeoverInput
		if err := rows.Scan(&item.ID, &item.Lease, &item.Body, &item.At); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// A pre-upgrade device operation with an unknown outcome still blocks takeover.
func deviceBusy(ctx context.Context, tx *sql.Tx, run ProjectRun) (bool, error) {
	var busy bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.device_operations WHERE project_id=$1 AND run_id=$2
 AND status IN ('executing','unknown'))`, run.ProjectID, run.ID).Scan(&busy)
	return busy, err
}
