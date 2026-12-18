package runstore

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"time"
)

const maintenanceLockID = 7337741002

func EmbeddedSchemaVersion() int {
	paths, _ := fs.Glob(migrations, "migrations/*.sql")
	return len(paths)
}

// CheckUpgradeSchema validates the current database without applying migrations.
func CheckUpgradeSchema(ctx context.Context, dsn string) error {
	pool, err := aegissPool(dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var product string
	if err := tx.QueryRowContext(ctx, `SELECT product FROM public.system_meta WHERE singleton`).Scan(&product); err != nil {
		return err
	}
	versions, err := recoveryMigrations(ctx, tx)
	if err != nil {
		return err
	}
	return validateRecoveryCatalog(RecoveryCatalog{
		BackupInventory: BackupInventory{SchemaStatus: SchemaStatus{Product: product, Version: len(versions)}},
		Migrations:      versions, Tables: recoveryTableList(0),
	})
}

// LockMaintenance keeps the PostgreSQL session open until the caller releases
// its lock. The server and filesystem maintenance use the same lock key.
func LockMaintenance(ctx context.Context, dsn string, exclusive bool) (func() error, error) {
	pool, err := aegissPool(dsn)
	if err != nil {
		return nil, err
	}
	conn, err := pool.Conn(ctx)
	if err != nil {
		pool.Close()
		return nil, err
	}
	release := func() error { return errors.Join(conn.Close(), pool.Close()) }
	query := `SELECT pg_try_advisory_lock_shared($1)`
	if exclusive {
		query = `SELECT pg_try_advisory_lock($1)`
	}
	var locked bool
	if err := conn.QueryRowContext(ctx, query, int64(maintenanceLockID)).Scan(&locked); err != nil {
		release()
		return nil, err
	}
	if !locked {
		release()
		return nil, errors.New("Aegiss database is in use by the server or another maintenance process")
	}
	return release, nil
}

type RecoveryHold struct {
	SourceInstance string    `json:"source_instance"`
	BackupID       string    `json:"backup_id"`
	RestoredAt     time.Time `json:"restored_at"`
}

func (s *AegissStore) RecoveryHold(ctx context.Context) (RecoveryHold, error) {
	var hold RecoveryHold
	err := s.pool.QueryRowContext(ctx, `SELECT source_instance::text,backup_id,restored_at FROM public.recovery_hold WHERE singleton AND released_at IS NULL`).
		Scan(&hold.SourceInstance, &hold.BackupID, &hold.RestoredAt)
	return hold, err
}
