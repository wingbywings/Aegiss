package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io/fs"
	"testing"
)

// replayFixtureMigrations repairs only the schema features a fixture rewound
// on its freshly created current database. All other migrations remain applied.
// OpenAegiss subsequently checks the complete migration ledger normally.
func replayFixtureMigrations(t *testing.T, ctx context.Context, pool *sql.DB, first, last int) {
	t.Helper()
	if first < 1 || first > last || last >= 88 {
		t.Fatalf("invalid historical fixture range %d..%d", first, last)
	}
	conn, err := pool.Conn(ctx)
	requireP0(t, err)
	defer conn.Close()
	versions, err := readAegissVersions(ctx, conn)
	requireP0(t, err)
	files, err := fs.Glob(migrations, "migrations/*.sql")
	requireP0(t, err)
	if len(versions) != len(files) || last > len(files) {
		t.Fatal("expected a fully migrated fixture database")
	}
	for v := first; v <= last; v++ {
		body, err := migrations.ReadFile(files[v-1])
		requireP0(t, err)
		checksum := fmt.Sprintf("%x", sha256.Sum256(body))
		if versions[v] != checksum {
			t.Fatalf("fixture migration %06d checksum mismatch", v)
		}
		_, err = conn.ExecContext(ctx, "DELETE FROM public.schema_migrations WHERE version=$1", v)
		requireP0(t, err)
		requireP0(t, applyAegissMigration(ctx, conn, v, checksum, string(body), nil))
	}
}
