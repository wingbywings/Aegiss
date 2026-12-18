package runstore

import (
	"database/sql"
	"errors"
	"testing"
)

func TestDeleteExplorationsAndProject(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := pool.ExecContext(ctx, query, args...)
		must(err)
	}
	check := func(query string, args ...any) {
		t.Helper()
		var ok bool
		must(pool.QueryRowContext(ctx, query, args...).Scan(&ok))
		if !ok {
			t.Fatal(query)
		}
	}
	must(store.SetInitialPassword(ctx, []byte("test")))
	p, err := store.CreateProject(ctx, "delete", "delete")
	must(err)
	other, err := store.CreateProject(ctx, "keep", "keep")
	must(err)
	keep, err := store.CreateExploration(ctx, other.ID, nil, "", "other", 1, 0)
	must(err)
	task, err := store.SaveProjectTask(ctx, p.ID, 0, 0, []byte(`{"goal":"test"}`), "old")
	must(err)
	run, err := store.CreateProjectRun(ctx, p.ID, task.ID, task.Revision, "run")
	must(err)
	chat, err := store.CreateConversation(ctx, &p.ID, "assistant", "hello", nil)
	must(err)
	hooks := DeletionHooks{Stop: func(DeletionScope) error { return nil }, Stage: func(DeletionScope) error { return nil }}
	noCleanup := DeletionHooks{
		Stop:  func(DeletionScope) error { t.Fatal("blocked deletion stopped work"); return nil },
		Stage: func(DeletionScope) error { t.Fatal("blocked deletion staged files"); return nil },
	}
	assertBlocked := func(err error, expected DeletionBlocker) {
		t.Helper()
		var blockers DeletionBlockers
		if !errors.As(err, &blockers) || len(blockers) != 1 || blockers[0] != expected {
			t.Fatalf("expected %+v, got %v (%+v)", expected, err, []DeletionBlocker(blockers))
		}
	}
	assertBlocked(store.DeleteProject(ctx, p.ID, p.Revision, noCleanup), DeletionBlocker{Task: task.ID, Run: run.ID})
	_, err = store.ControlQueuedRun(ctx, p.ID, run.ID, RunControl{Actor: OwnerControlActor, Action: "cancel", Revision: run.Revision, Key: "manual"})
	must(err)
	for _, status := range []string{"open", "paused", "cancelled", "achieved", "failed"} {
		exp, err := store.CreateExploration(ctx, p.ID, nil, "", status, 1, 0)
		must(err)
		exec("UPDATE explorations SET status=$2 WHERE id=$1", exp.ID, status)
		doc, err := store.PublishDomainArtifact(ctx, p.ID, DomainArtifact{Task: &exp.ID, Name: "report", Path: "report.md"}, []byte(status))
		must(err)
		exec(`INSERT INTO knowledge_versions(project_id,category,body,evidence,state,source_task,source_node,artifact_id)
			SELECT $1,'fact','content','proof','pending',$2,id,$3 FROM exploration_nodes WHERE exploration_id=$2 LIMIT 1`, p.ID, exp.ID, doc.ID)
		exec(`INSERT INTO domain_mcp_calls(project_id,server_id,tool,role,exploration_id,status) VALUES($1,1,'tool','worker',$2,'ok')`, p.ID, exp.ID)
		exec(`INSERT INTO knowledge_uses(project_id,version_id,exploration_id,role,channel)
			SELECT project_id,id,source_task,'planner','context' FROM knowledge_versions WHERE source_task=$1`, exp.ID)
		exec(`INSERT INTO approval_requests(project_id,exploration_id,tool) VALUES($1,$2,'read')`, p.ID, exp.ID)
		exec(`INSERT INTO llm_records(project_id,session_id,status) VALUES($1,'exp'||$2::bigint||'-main','ok')`, p.ID, exp.ID)
		if status == "open" {
			assertBlocked(store.DeleteExploration(ctx, exp.ID, noCleanup), DeletionBlocker{Task: exp.ID})
			check("SELECT status='open' FROM explorations WHERE id=$1", exp.ID)
			check("SELECT count(*)=1 FROM approval_requests WHERE exploration_id=$1", exp.ID)
			must(store.SetExplorationStatus(ctx, exp.ID, "cancelled", "manual"))
		}
		if status == "paused" {
			// Simulate a resume between the initial check and the row lock.
			race := noCleanup
			race.Stop = func(DeletionScope) error { return store.SetExplorationStatus(ctx, exp.ID, "open", "") }
			assertBlocked(store.DeleteExploration(ctx, exp.ID, race), DeletionBlocker{Task: exp.ID})
			must(store.SetExplorationStatus(ctx, exp.ID, "paused", ""))
		}
		must(store.DeleteExploration(ctx, exp.ID, hooks))
		check(`SELECT NOT EXISTS(SELECT FROM knowledge_uses) AND NOT EXISTS(SELECT FROM approval_requests) AND NOT EXISTS(SELECT FROM llm_records)`)
		if err := store.DeleteExploration(ctx, exp.ID, hooks); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		check("SELECT NOT EXISTS(SELECT FROM exploration_nodes WHERE exploration_id=$1) AND NOT EXISTS(SELECT FROM domain_mcp_calls WHERE exploration_id=$1)", exp.ID)
		check(`SELECT count(*)=1 FROM domain_artifacts a JOIN knowledge_versions k ON k.artifact_id=a.id
			WHERE a.id=$1 AND a.source_task IS NULL AND k.source_task IS NULL AND k.source_node IS NULL`, doc.ID)
	}
	active, err := store.CreateExploration(ctx, p.ID, nil, "", "oldest", 1, 0)
	must(err)
	exec(`INSERT INTO explorations(project_id,goal,status) SELECT $1,'bulk','cancelled' FROM generate_series(1,200)`, p.ID)
	blockers, err := store.ProjectDeletionBlockers(ctx, p.ID)
	must(err)
	if len(blockers) != 1 || blockers[0].Task != active.ID {
		t.Fatal("missed active task beyond first page")
	}
	assertBlocked(store.DeleteProject(ctx, p.ID, p.Revision, noCleanup), DeletionBlocker{Task: active.ID})
	check("SELECT status='open' FROM explorations WHERE id=$1", active.ID)
	check("SELECT count(*)=1 FROM conversations WHERE project_id=$1", p.ID)
	must(store.SetExplorationStatus(ctx, active.ID, "paused", ""))
	race := noCleanup
	race.Stop = func(DeletionScope) error { return store.SetExplorationStatus(ctx, active.ID, "open", "") }
	assertBlocked(store.DeleteProject(ctx, p.ID, p.Revision, race), DeletionBlocker{Task: active.ID})
	must(store.SetExplorationStatus(ctx, active.ID, "cancelled", "manual"))
	exec(`INSERT INTO domain_references SELECT $1,min(id),(SELECT min(id) FROM domain_artifacts),now() FROM explorations WHERE project_id=$1`, p.ID)
	exec(`UPDATE domain_artifacts SET source_task=(SELECT min(id) FROM explorations WHERE project_id=$1) WHERE project_id=$1`, p.ID)
	exec(`INSERT INTO mcp_servers(name,transport,project_ids) VALUES('shared','stdio',jsonb_build_array($1::bigint,$2::bigint)),('only','stdio',jsonb_build_array($1::bigint)),('global','stdio','[]')`, p.ID, other.ID)
	if err := store.DeleteProject(ctx, p.ID, p.Revision+1, hooks); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	exec(`WITH u AS (INSERT INTO uploads(project_id,path,sha256,size_bytes) VALUES($1,'archive.zip',encode(sha256('shared'),'hex'),6) RETURNING id,sha256)
		INSERT INTO skill_candidates(upload_id,manifest,archive_sha256) SELECT id,'{}',sha256 FROM u`, p.ID)
	hooks.ReadSkill = func(path string, upload ProjectUpload) ([]byte, error) {
		if path != "archive.zip" || upload.Size != 6 {
			t.Fatal("wrong global skill source")
		}
		return []byte("shared"), nil
	}
	fail := errors.New("stage failed")
	hooks.Stage = func(scope DeletionScope) error {
		if scope.Project != p.ID || len(scope.Explorations) != 201 || len(scope.Conversations) != 1 || scope.Conversations[0] != chat.ID {
			t.Fatalf("bad scope: %+v", scope)
		}
		return fail
	}
	if err := store.DeleteProject(ctx, p.ID, p.Revision, hooks); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	check("SELECT count(*)=201 FROM explorations WHERE project_id=$1", p.ID)
	check("SELECT count(*)=1 FROM runs WHERE project_id=$1", p.ID)
	hooks.Stage = func(DeletionScope) error { return nil }
	must(store.DeleteProject(ctx, p.ID, p.Revision, hooks))
	check("SELECT count(*)=1 AND min(id)=$1 FROM explorations", keep.ID)
	check("SELECT count(*)=1 FROM skill_candidates WHERE upload_id IS NULL AND archive='shared'")
	check("SELECT count(*)=1 AND min(id)=$1 FROM projects", other.ID)
	check(`SELECT count(*)=2 AND bool_and((name='global' AND project_ids='[]') OR (name='shared' AND project_ids=jsonb_build_array($1::bigint))) FROM mcp_servers`, other.ID)
	for _, table := range []string{"outbox", "tasks", "runs", "conversations", "domain_artifacts", "domain_references", "knowledge_versions"} {
		check("SELECT NOT EXISTS(SELECT FROM " + table + ")")
	}
	_, err = store.CreateProject(ctx, "delete", "delete")
	must(err)
}
