package runstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
)

type RetentionAttempt struct {
	Project int64 `json:"project_id,string"`
	Run     int64 `json:"run_id,string"`
	Attempt int64 `json:"attempt_id,string"`
	Staged  bool  `json:"staged"`
}

func (a RetentionAttempt) Path() string {
	return fmt.Sprintf("projects/%d/runs/%d/attempts/%d", a.Project, a.Run, a.Attempt)
}

func (a RetentionAttempt) StagingPath() string {
	return fmt.Sprintf(".aegiss-retention/%d-%d-%d", a.Project, a.Run, a.Attempt)
}

func ReadRetention(ctx context.Context, dsn string, project int64, cutoff time.Time) (BackupInventory, []RetentionAttempt, error) {
	pool, err := aegissPool(dsn)
	if err != nil {
		return BackupInventory{}, nil, err
	}
	defer pool.Close()
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return BackupInventory{}, nil, err
	}
	defer tx.Rollback()
	inventory, err := backupInventoryTx(ctx, tx, project)
	if err != nil {
		return inventory, nil, err
	}
	protected := make(map[string]bool)
	for _, file := range inventory.Files {
		if dir := path.Dir(file.Path); path.Base(dir) == "out" {
			protected[path.Dir(dir)] = true
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT a.project_id,a.run_id,a.id,e.id IS NOT NULL
	 FROM public.run_attempts a JOIN public.runs r ON (r.project_id,r.id)=(a.project_id,a.run_id)
	 LEFT JOIN public.retention_events e ON (e.project_id,e.run_id,e.attempt_id)=(a.project_id,a.run_id,a.id)
	 WHERE ($1::bigint=0 OR a.project_id=$1) AND a.lease_until<$2 AND a.effect='file'
	 AND a.state IN ('succeeded','failed','expired','interrupted') AND r.state IN ('completed','partial','failed','cancelled')
	 AND e.reclaimed_at IS NULL AND NOT EXISTS(SELECT 1 FROM public.retention_project_locks p WHERE p.project_id=a.project_id)
	 AND NOT EXISTS(SELECT 1 FROM public.run_control_operations c WHERE c.project_id=a.project_id AND c.run_id=a.run_id AND c.state IN ('pending','approved'))
	 AND NOT EXISTS(SELECT 1 FROM public.run_attempts p WHERE p.project_id=a.project_id AND p.run_id=a.run_id AND p.state IN ('running','unknown'))
	 AND NOT EXISTS(SELECT 1 FROM public.managed_operations m WHERE m.attempt_id=a.id AND m.state IN ('queued','leased'))
	 AND NOT EXISTS(SELECT 1 FROM public.device_operations d WHERE d.project_id=a.project_id AND d.run_id=a.run_id AND d.status IN ('executing','unknown'))
	 ORDER BY a.project_id,a.run_id,a.id`, project, cutoff)
	if err != nil {
		return inventory, nil, err
	}
	defer rows.Close()
	var result []RetentionAttempt
	for rows.Next() {
		var item RetentionAttempt
		if err := rows.Scan(&item.Project, &item.Run, &item.Attempt, &item.Staged); err != nil {
			return inventory, nil, err
		}
		if !protected[item.Path()] {
			result = append(result, item)
		}
	}
	return inventory, result, rows.Err()
}

func MarkRetainedCleanup(ctx context.Context, dsn string, item RetentionAttempt, complete bool) error {
	pool, err := aegissPool(dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	if complete {
		_, err = pool.ExecContext(ctx, `UPDATE public.retention_events SET reclaimed_at=coalesce(reclaimed_at,clock_timestamp())
		 WHERE project_id=$1 AND run_id=$2 AND attempt_id=$3`, item.Project, item.Run, item.Attempt)
	} else {
		_, err = pool.ExecContext(ctx, `INSERT INTO public.retention_events(project_id,run_id,attempt_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`,
			item.Project, item.Run, item.Attempt)
	}
	return err
}

func SetRetentionLock(ctx context.Context, dsn string, project int64, reason string, undo bool) error {
	reason = strings.TrimSpace(reason)
	if project <= 0 || (!undo && (reason == "" || len(reason) > 500)) {
		return errors.New("specify a project and a retention lock reason")
	}
	pool, err := aegissPool(dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	if undo {
		_, err = pool.ExecContext(ctx, `DELETE FROM public.retention_project_locks WHERE project_id=$1`, project)
	} else {
		_, err = pool.ExecContext(ctx, `INSERT INTO public.retention_project_locks(project_id,reason) VALUES($1,$2)
		 ON CONFLICT(project_id) DO UPDATE SET reason=excluded.reason`, project, reason)
	}
	return err
}
