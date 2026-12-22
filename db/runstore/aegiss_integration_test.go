package runstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func newAegissTestDatabase(t *testing.T) (context.Context, string, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("AEGISS_INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("set AEGISS_INTEGRATION_DSN to an isolated PostgreSQL cluster")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid AEGISS_INTEGRATION_DSN")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	admin := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = admin.Close() })
	name := "aegiss_test_" + strings.ToLower(rand.Text())
	dbName := pgx.Identifier{name}.Sanitize()
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(cleanup, "DROP DATABASE "+dbName); err != nil {
			t.Errorf("clean isolated test database: %v", err)
		}
	})
	testConfig := cfg.Copy()
	testConfig.Database = name
	pool := stdlib.OpenDB(*testConfig)
	t.Cleanup(func() { _ = pool.Close() })
	return ctx, dsnForAegissTest(t, dsn, name), pool
}

func dsnForAegissTest(t *testing.T, dsn, dbName string) string {
	t.Helper()
	// Appending the query parameter overrides the maintenance database without
	// changing the credentials or the test cluster's Unix socket.
	if !strings.HasPrefix(dsn, "postgresql://") && !strings.HasPrefix(dsn, "postgres://") {
		t.Fatal("AEGISS_INTEGRATION_DSN must be a PostgreSQL URL")
	}
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	return dsn + separator + "dbname=" + dbName
}

func TestAegissMigrationAndScopedRuns(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	var open sync.WaitGroup
	for range 2 {
		open.Go(func() {
			store, err := OpenAegiss(ctx, dsn)
			if err != nil {
				t.Error(err)
				return
			}
			defer store.Close()
			if status, err := store.SchemaStatus(ctx); err != nil || status.Product != "aegiss" || status.Version != EmbeddedSchemaVersion() {
				t.Errorf("schema status: %+v, %v", status, err)
			}
		})
	}
	open.Wait()
	var retired int
	if err := pool.QueryRowContext(ctx, `SELECT count(*) FROM pg_catalog.pg_class
		WHERE relnamespace='public'::regnamespace AND (starts_with(relname, 'method_')
        OR relname IN ('notify_channels','notify_deliveries','channel_callbacks','channel_deliveries','task_triggers','trigger_history'))`).Scan(&retired); err != nil {
		t.Fatal(err)
	}
	if retired != 0 {
		t.Fatalf("found %d retired database objects after migration", retired)
	}
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetInitialPassword(ctx, []byte("test-hash")); err != nil {
		t.Fatal(err)
	}
	first, err := store.CreateProject(ctx, "Demo", "project-a")
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateProject(ctx, "Demo", "project-b")
	if err != nil {
		t.Fatal(err)
	}
	var upload int64
	if err := pool.QueryRowContext(ctx, `
		INSERT INTO public.uploads(project_id, path, sha256, size_bytes)
		VALUES ($1, 'input.txt', repeat('a', 64), 4) RETURNING id
	`, first.ID).Scan(&upload); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"goal": "summarize text", "input_versions": []string{strconv.FormatInt(upload, 10)}})
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.SaveProjectTask(ctx, first.ID, 0, 0, data, "task")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetProjectTask(ctx, second.ID, task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("foreign project task read returned %v", err)
	}
	otherTask, err := store.SaveProjectTask(ctx, second.ID, 0, 0, data, "task")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectRun(ctx, second.ID, otherTask.ID, otherTask.Revision, "cross-project"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("foreign input run returned %v", err)
	}
	var firstRun ProjectRun
	for _, key := range []string{"run-1", "run-1", "run-2"} {
		run, err := store.CreateProjectRun(ctx, first.ID, task.ID, task.Revision, key)
		if err != nil {
			t.Fatal(err)
		}
		if firstRun.ID == 0 {
			firstRun = run
		}
		if (key == "run-1") != (firstRun.ID == run.ID) {
			t.Fatalf("unexpected run identity for %q: %+v", key, run)
		}
	}
	if _, err := store.GetProjectRun(ctx, second.ID, firstRun.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("foreign run read returned %v", err)
	}
	var runs, events, outbox, inputs int
	err = pool.QueryRowContext(ctx, `
		SELECT (SELECT count(*) FROM runs), (SELECT count(*) FROM run_events),
		       (SELECT count(*) FROM outbox), (SELECT count(*) FROM run_inputs WHERE snapshot->>'sha256' = repeat('a', 64))
	`).Scan(&runs, &events, &outbox, &inputs)
	if err != nil || runs != 2 || events != 2 || outbox != 2 || inputs != 2 {
		t.Fatalf("runs=%d events=%d outbox=%d inputs=%d err=%v", runs, events, outbox, inputs, err)
	}
	var controls sync.WaitGroup
	outcomes := make(chan error, 2)
	for _, action := range []string{"pause", "cancel"} {
		controls.Go(func() {
			_, err := store.ControlQueuedRun(ctx, first.ID, firstRun.ID, RunControl{Actor: OwnerControlActor, Revision: 1, Action: action, Reason: "race", Key: action})
			outcomes <- err
		})
	}
	controls.Wait()
	close(outcomes)
	winners := 0
	for err := range outcomes {
		if err == nil {
			winners++
		} else if !errors.Is(err, ErrAegissStale) {
			t.Fatalf("concurrent control returned %v", err)
		}
	}
	if winners != 1 {
		t.Fatalf("concurrent control had %d winners", winners)
	}
	replayed, err := store.RunEvents(ctx, first.ID, firstRun.ID, 1, 10)
	if err != nil || len(replayed) != 1 || replayed[0].Seq != 2 {
		t.Fatalf("replayed events: %+v, %v", replayed, err)
	}
	foreign, err := store.RunEvents(ctx, second.ID, firstRun.ID, 0, 10)
	if err != nil || len(foreign) != 0 {
		t.Fatalf("foreign events: %+v, %v", foreign, err)
	}
	if _, err := pool.ExecContext(ctx, `UPDATE public.schema_migrations SET checksum = 'changed'`); err != nil {
		t.Fatal(err)
	}
	if reopened, err := OpenAegiss(ctx, dsn); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		if reopened != nil {
			reopened.Close()
		}
		t.Fatalf("checksum validation returned %v", err)
	}
}

func TestAegissMigrationRejectsExistingDatabase(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	if _, err := pool.ExecContext(ctx, "CREATE TABLE public.companies(id bigint PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	store, err := OpenAegiss(ctx, dsn)
	if store != nil {
		store.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "no Aegiss product marker") {
		t.Fatalf("existing database returned %v", err)
	}
	var pristine bool
	if err := pool.QueryRowContext(ctx, "SELECT to_regclass('public.system_meta') IS NULL").Scan(&pristine); err != nil || !pristine {
		t.Fatalf("legacy database was modified, err=%v", err)
	}
}

func TestAegissMigrationFailureRollsBack(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := applyAegissMigrationTx(ctx, conn, 1, "test", "CREATE TABLE public.partial_table(id int); SELECT 1/0", nil); err == nil {
		t.Fatal("expected failed migration")
	}
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatalf("recover after failed migration: %v", err)
	}
	defer store.Close()
}
