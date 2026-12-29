package runstore

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"testing"
)

func TestLegacyResearchUpgradeGuard(t *testing.T) {
	for _, version := range []int{69, 87} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			ctx, _, db := newAegissTestDatabase(t)
			conn, err := db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			files, err := fs.Glob(migrations, "migrations/*.sql")
			if err != nil || len(files) < 88 {
				t.Fatalf("migration files: %v", err)
			}
			for i, file := range files[:version] {
				data, err := migrations.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				if err := applyAegissMigration(ctx, conn, i+1, fmt.Sprintf("%x", sha256.Sum256(data)), string(data), nil); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := conn.ExecContext(ctx, `
				WITH p AS (INSERT INTO public.projects(name) VALUES ('legacy') RETURNING id)
				INSERT INTO public.research_series(project_id,title) SELECT id,'keep me' FROM p`); err != nil {
				t.Fatal(err)
			}
			if err := migrateAegiss(ctx, conn, nil); !errors.Is(err, errLegacyResearch) {
				t.Fatalf("expected upgrade refusal, got %v", err)
			}
			var current, retained int
			if err := conn.QueryRowContext(ctx, `SELECT max(version),(SELECT count(*) FROM public.research_series WHERE title='keep me') FROM public.schema_migrations`).Scan(&current, &retained); err != nil || current != version || retained != 1 {
				t.Fatalf("version=%d retained=%d err=%v", current, retained, err)
			}
			if version == 87 {
				// Simulate a writer populating the DB after preflight by
				// entering the migration transaction directly.
				data, err := migrations.ReadFile(files[87])
				if err != nil {
					t.Fatal(err)
				}
				if err = applyAegissMigrationTx(ctx, conn, 88, fmt.Sprintf("%x", sha256.Sum256(data)), string(data), nil); !errors.Is(err, errLegacyResearch) {
					t.Fatalf("transaction guard returned %v", err)
				}
			}
			// Upgrade an empty research schema normally, preserving unrelated projects.
			if _, err := conn.ExecContext(ctx, "DELETE FROM public.research_series WHERE title='keep me'"); err != nil {
				t.Fatal(err)
			}
			if err := migrateAegiss(ctx, conn, nil); err != nil {
				t.Fatal(err)
			}
			if err := conn.QueryRowContext(ctx, `SELECT max(version),(SELECT count(*) FROM public.projects WHERE name='legacy') FROM public.schema_migrations`).Scan(&current, &retained); err != nil || current != len(files) || retained != 1 {
				t.Fatalf("version=%d retained=%d err=%v", current, retained, err)
			}
		})
	}
}
