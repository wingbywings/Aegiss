package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/pgmigration"
)

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed preserve_research_reports.sql
var preserveResearchReportsSQL string

const (
	maxOpenConns  = 32
	schemaLockKey = 7337741001
)

var schemaDeadlockRetryDelays = [...]time.Duration{
	100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, time.Second,
}

// AegissStore owns the new standalone schema. The legacy Open path remains
// available to the existing regression tests during the transition.
type AegissStore struct {
	pauseNotify atomic.Pointer[func(int64)]
	pool        *sql.DB
	vault       atomic.Pointer[credential.Vault]
}

// SetVault configures the Vault used to encrypt and decrypt sensitive database
// fields at rest. Passing nil disables encryption and keeps legacy reads working.
func (s *AegissStore) SetVault(v *credential.Vault) {
	if s == nil {
		return
	}
	s.vault.Store(v)
}

// Vault returns the currently configured field-encryption Vault, or nil.
func (s *AegissStore) Vault() *credential.Vault {
	if s == nil {
		return nil
	}
	return s.vault.Load()
}

func (s *AegissStore) sealSecretField(purpose, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	v := s.Vault()
	if v == nil {
		return plain, nil
	}
	return v.SealString(purpose, plain)
}

func (s *AegissStore) openSecretField(purpose, stored string) (string, error) {
	if !credential.IsEncryptedString(stored) {
		return stored, nil
	}
	return s.Vault().OpenString(purpose, stored)
}

type SchemaStatus struct {
	Product    string `json:"product"`
	InstanceID string `json:"instance_id"`
	Version    int    `json:"schema_version"`
}

func OpenAegiss(ctx context.Context, dsn string) (*AegissStore, error) {
	return OpenAegissWithUploads(ctx, dsn, nil)
}

type SkillUploadReader func(project int64, path string, upload ProjectUpload) ([]byte, error)

// OpenAegissWithUploads preserves global skills backed by legacy project files during upgrades.
func OpenAegissWithUploads(ctx context.Context, dsn string, readSkill SkillUploadReader) (*AegissStore, error) {
	pool, err := aegissPool(dsn)
	if err != nil {
		return nil, err
	}
	pool.SetConnMaxIdleTime(5 * time.Minute)

	if err := pool.PingContext(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to Aegiss PostgreSQL: %w", err)
	}
	if err := pgmigration.WithLock(ctx, pool, schemaLockKey, func(conn *sql.Conn) error {
		var fresh bool
		if err := conn.QueryRowContext(ctx, "SELECT to_regclass('public.system_meta') IS NULL").Scan(&fresh); err != nil {
			return err
		}
		if err := migrateAegiss(ctx, conn, readSkill); err != nil {
			return err
		}
		return seedBuiltinSkills(ctx, conn, fresh)
	}); err != nil {
		pool.Close()
		return nil, fmt.Errorf("initialize Aegiss schema: %w", err)
	}
	return &AegissStore{pool: pool}, nil
}

func aegissPool(dsn string) (*sql.DB, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection string")
	}
	cfg.RuntimeParams["search_path"] = "pg_catalog, public"
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(maxOpenConns)
	pool.SetMaxIdleConns(maxOpenConns)
	pool.SetConnMaxLifetime(30 * time.Minute)
	return pool, nil
}

func (s *AegissStore) Close() error { return s.pool.Close() }

func (s *AegissStore) SchemaStatus(ctx context.Context) (SchemaStatus, error) {
	var status SchemaStatus
	err := s.pool.QueryRowContext(ctx, `
		SELECT product, instance_id::text, (SELECT max(version) FROM public.schema_migrations)
		FROM public.system_meta WHERE singleton
	`).Scan(&status.Product, &status.InstanceID, &status.Version)
	return status, err
}

func migrateAegiss(ctx context.Context, conn *sql.Conn, readSkill SkillUploadReader) error {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.New("no embedded Aegiss migrations")
	}
	current, err := readAegissVersions(ctx, conn)
	if err != nil {
		return err
	}
	if len(current) > len(files) {
		return errors.New("database migration version newer than this build")
	}
	// Reject before applying even an intermediate migration to a legacy database.
	if len(current) >= 69 && len(current) < 88 {
		if err := guardLegacyResearch(ctx, conn); err != nil {
			return err
		}
	}
	for index, path := range files {
		version, err := strconv.Atoi(strings.SplitN(filepath.Base(path), "_", 2)[0])
		if err != nil || version != index+1 {
			return fmt.Errorf("invalid migration sequence at %q", path)
		}
		data, err := migrations.ReadFile(path)
		if err != nil {
			return err
		}
		checksum := fmt.Sprintf("%x", sha256.Sum256(data))
		if version <= len(current) {
			if !aegissMigrationChecksumMatches(version, current[version], checksum) {
				return fmt.Errorf("migration %06d checksum mismatch", version)
			}
			continue
		}
		if err := applyAegissMigration(ctx, conn, version, checksum, string(data), readSkill); err != nil {
			return fmt.Errorf("apply migration %06d: %w", version, err)
		}
	}
	return nil
}

// Migration 000101 was merged into main (PR #34) with the report-preservation
// SQL inlined before it was extracted back to preserveResearchReportsSQL so
// earlier production databases stay compatible.
const mainUnifiedMigration101Checksum = "2973771d318b2d19de6d0d61b26920d67b7bdaa174f3ce9396348c1f298851c2"

func aegissMigrationChecksumMatches(version int, recorded, expected string) bool {
	if recorded == expected {
		return true
	}
	return version == 101 && recorded == mainUnifiedMigration101Checksum
}

func readAegissVersions(ctx context.Context, conn *sql.Conn) (map[int]string, error) {
	var hasMarker, hasObjects bool
	err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.system_meta') IS NOT NULL, EXISTS (
			SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
		)
	`).Scan(&hasMarker, &hasObjects)
	if err != nil {
		return nil, err
	}
	versions := make(map[int]string)
	if !hasMarker {
		if hasObjects {
			return nil, errors.New("database already contains objects and has no Aegiss product marker")
		}
		return versions, nil
	}
	var product string
	if err := conn.QueryRowContext(ctx, `SELECT product FROM public.system_meta WHERE singleton`).Scan(&product); err != nil {
		return nil, fmt.Errorf("cannot verify database product marker: %w", err)
	}
	if product != "aegiss" {
		return nil, errors.New("database belongs to another product")
	}
	rows, err := conn.QueryContext(ctx, `SELECT version, checksum FROM public.schema_migrations ORDER BY version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var version int
		var checksum string
		if err := rows.Scan(&version, &checksum); err != nil {
			return nil, err
		}
		if version != len(versions)+1 {
			return nil, errors.New("database migration history has a gap")
		}
		versions[version] = checksum
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(versions) == 0 {
		return nil, errors.New("Aegiss product marker has no migration history")
	}
	return versions, nil
}

func applyAegissMigration(ctx context.Context, conn *sql.Conn, version int, checksum, statement string, readSkill SkillUploadReader) error {
	for attempt := 0; ; attempt++ {
		err := applyAegissMigrationTx(ctx, conn, version, checksum, statement, readSkill)
		if !pgmigration.IsDeadlock(err) || attempt >= len(schemaDeadlockRetryDelays) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(schemaDeadlockRetryDelays[attempt]):
		}
	}
}

var errLegacyResearch = errors.New("migration 000088 would delete legacy continuous research data; upgrade stopped. Back up the database and migrate the research data separately before retrying")

// All research_* tables introduced by migrations 69 and 70 have a direct
// or transitive foreign key to research_series. Feedback can outlive a series.
func guardLegacyResearch(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) error {
	var populated bool
	if err := q.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM public.research_series)
		    OR EXISTS(SELECT 1 FROM public.knowledge_feedback WHERE series_id IS NOT NULL OR period_id IS NOT NULL)`).Scan(&populated); err != nil {
		return fmt.Errorf("check legacy research before migration 000088: %w", err)
	}
	if populated {
		return errLegacyResearch
	}
	return nil
}

func applyAegissMigrationTx(ctx context.Context, conn *sql.Conn, version int, checksum, statement string, readSkill SkillUploadReader) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if version == 88 {
		// Preflight is advisory: block writers and recheck in a separate
		// statement so a concurrently committed insert is visible.
		if _, err := tx.ExecContext(ctx, `LOCK TABLE public.research_series, public.knowledge_feedback IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		if err := guardLegacyResearch(ctx, tx); err != nil {
			return err
		}
	}
	if version == 101 || version == 104 {
		// 000101 is frozen at the checksum already applied in production.
		// Copy surviving research reports before that migration drops the tables.
		if _, err := tx.ExecContext(ctx, preserveResearchReportsSQL); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, statement); err != nil {
		return err
	}
	if version == 66 {
		if err := retireProjects(ctx, tx, readSkill); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO public.schema_migrations(version, checksum) VALUES ($1, $2)`, version, checksum); err != nil {
		return err
	}
	return tx.Commit()
}

// DBStats exposes PostgreSQL connection pool telemetry for system metrics.
func (s *AegissStore) DBStats() sql.DBStats {
	if s == nil || s.pool == nil {
		return sql.DBStats{}
	}
	return s.pool.Stats()
}
