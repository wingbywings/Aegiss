package runstore

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"testing"
)

func TestDomainVisibilityUpgrade(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	conn, err := pool.Conn(ctx)
	must(err)
	defer conn.Close()
	files, err := fs.Glob(migrations, "migrations/*.sql")
	must(err)
	for i, file := range files[:65] {
		data, err := migrations.ReadFile(file)
		must(err)
		must(applyAegissMigration(ctx, conn, i+1, fmt.Sprintf("%x", sha256.Sum256(data)), string(data), nil))
	}
	_, err = conn.ExecContext(ctx, `
        INSERT INTO accounts(password_hash) VALUES ('test');
        INSERT INTO projects(name,kind) VALUES ('Keep','standard'), ('Remove','temporary');
        INSERT INTO explorations(project_id,goal,status) VALUES (2,'remove','open'),(1,'keep','paused');
        INSERT INTO conversations(project_id,title) VALUES (1,'keep'),(2,'remove');
        INSERT INTO tasks(project_id) VALUES (2);
        INSERT INTO task_revisions(project_id,task_id,revision,definition) VALUES (2,1,1,'{}');
        INSERT INTO runs(project_id,task_id,task_revision,state) VALUES (2,1,1,'queued');
        INSERT INTO mcp_servers(name,transport,project_ids) VALUES ('shared','stdio','[1,2]'),('only','stdio','[2]');
        INSERT INTO api_tokens(project_id,name,token_hash,token_prefix) VALUES (2,'retire','token','prefix');
    `)
	must(err)
	s, err := OpenAegiss(ctx, dsn)
	must(err)
	defer s.Close()
	var ok bool
	must(conn.QueryRowContext(ctx, `SELECT (SELECT count(*)=1 AND bool_and(id=1 AND mcp_visible) FROM projects)
        AND (SELECT count(*)=1 AND bool_and(project_id=1) FROM explorations)
        AND (SELECT count(*)=1 AND bool_and(project_id=1) FROM conversations)
        AND NOT EXISTS(SELECT FROM runs) AND NOT EXISTS(SELECT FROM api_tokens)
        AND NOT EXISTS(SELECT FROM information_schema.columns WHERE table_name='projects' AND column_name='kind')
        AND to_regclass('public.task_transfer_notes') IS NULL
        AND (SELECT count(*)=1 AND bool_and(name='shared' AND project_ids='[1]') FROM mcp_servers)`).Scan(&ok))
	if !ok {
		t.Fatal("upgrade did not preserve the expected domain and grants")
	}
	retry := errors.New("retry cleanup")
	if err := s.DrainRetiredProjects(ctx, func(DeletionScope) error { return retry }); !errors.Is(err, retry) {
		t.Fatal(err)
	}
	calls := 0
	must(s.DrainRetiredProjects(ctx, func(scope DeletionScope) error {
		calls++
		if scope.Project != 2 || !scope.WholeProject || !slices.Equal(scope.Explorations, []int64{1}) || !slices.Equal(scope.Conversations, []int64{2}) {
			t.Fatalf("unexpected cleanup: %+v", scope)
		}
		return nil
	}))
	if calls != 1 {
		t.Fatal("lost cleanup")
	}
	p, err := s.CreateProject(ctx, "New", "create")
	must(err)
	if p.MCPVisible {
		t.Fatal("new domain exposed")
	}
	visible, err := s.ListMCPProjects(ctx, 0, 100)
	must(err)
	if len(visible) != 1 || visible[0].ID != 1 {
		t.Fatal(visible)
	}
	on := true
	updated, err := s.UpdateProject(ctx, p.ID, p.Revision, nil, &on)
	must(err)
	if !updated.MCPVisible || updated.Name != p.Name {
		t.Fatal(updated)
	}
	name := "Changed"
	if _, err := s.UpdateProject(ctx, p.ID, p.Revision, &name, nil); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	updated, err = s.UpdateProject(ctx, p.ID, updated.Revision, &name, nil)
	must(err)
	if !updated.MCPVisible || updated.Name != name {
		t.Fatal(updated)
	}
}
