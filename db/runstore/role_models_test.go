package runstore

import (
	"errors"
	"slices"
	"testing"
)

func TestGlobalRoleModelsWithoutDomains(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	roles, err := s.ListRoleModels(ctx)
	want := []RoleModel{{Key: "assistant", Version: 1, ThinkingDisabled: true}, {Key: "auto", Version: 1, ThinkingDisabled: true}, {Key: "goals", Version: 1, ThinkingDisabled: true}, {Key: "main", Version: 1, ThinkingDisabled: true}, {Key: "memory", Version: 1, ThinkingDisabled: true}, {Key: "planner", Version: 1, ThinkingDisabled: true}, {Key: "research_planner", Version: 1, ThinkingDisabled: true}, {Key: "worker", Version: 1, ThinkingDisabled: true}}
	if err != nil || !slices.Equal(roles, want) {
		t.Fatalf("defaults: %+v %v", roles, err)
	}
	for _, bad := range [][]RoleModel{
		nil, {roles[0], roles[0]}, {{Key: "planner", Version: 1, Locked: true}},
		{{Key: "worker.1", Version: 1}}, {{Key: "subplanner", Version: 1}}, {{Key: "reviewer", Version: 1}},
	} {
		if _, err := s.SaveRoleModels(ctx, bad); !errors.Is(err, ErrInvalidRoleModel) {
			t.Errorf("accepted %+v: %v", bad, err)
		}
	}
	roles[4].Model, roles[4].Locked = "memory-model", true
	roles[5].Model, roles[5].Locked = "test-model", true
	if _, err := s.SaveRoleModels(ctx, roles); err != nil {
		t.Fatal(err)
	}
	role, err := s.GlobalRole(ctx, "planner")
	if err != nil || role.Model != "test-model" || !role.Locked {
		t.Fatalf("planner: %+v %v", role, err)
	}
	memory, err := s.GlobalRole(ctx, "memory")
	if err != nil || memory.Model != "memory-model" || !memory.Locked || !memory.ThinkingDisabled {
		t.Fatalf("memory: %+v %v", memory, err)
	}
	if _, err := s.SaveRoleModels(ctx, []RoleModel{{Key: "memory", Version: 2, Model: "memory-model", Locked: true, ThinkingDisabled: false}, {Key: "planner", Version: 2, Model: "test-model", Locked: true, ThinkingDisabled: false}}); err != nil {
		t.Fatal(err)
	}
	memory, err = s.GlobalRole(ctx, "memory")
	planner, plannerErr := s.GlobalRole(ctx, "planner")
	if err != nil || plannerErr != nil || memory.ThinkingDisabled || !planner.ThinkingDisabled {
		t.Fatalf("thinking: memory=%+v planner=%+v %v %v", memory, planner, err, plannerErr)
	}
}

func TestGlobalRoleModelMigration(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// Recreate the migration boundary in a disposable database.
	if _, err = pool.ExecContext(ctx, `
 BEGIN;
 ALTER TABLE public.knowledge_versions DROP COLUMN aliases, DROP COLUMN object_aliases;
 ALTER TABLE public.knowledge_uses DROP COLUMN reason;
 DROP TABLE public.knowledge_audit_pairs,public.knowledge_audit_runs,public.knowledge_audit_settings;
 ALTER TABLE public.llm_profiles DROP COLUMN disabled;
 ALTER TABLE public.projects DROP COLUMN session_tools, DROP COLUMN session_tools_revision;
 DROP TABLE public.global_role_models;
 ALTER TABLE public.conversations DROP COLUMN instance_model_id;
 `+approvalSchema53+`DELETE FROM public.schema_migrations WHERE version>=43;
 INSERT INTO public.projects(name) VALUES ('A'),('B');
 INSERT INTO public.agent_roles(project_id,role_key,current_version)
 SELECT p.id,k,1 FROM public.projects p CROSS JOIN unnest(ARRAY['main','planner','worker','worker.1']) k;
 INSERT INTO public.agent_versions(project_id,role_key,kind,label,version,model,model_locked)
 SELECT project_id,role_key,split_part(role_key,'.',1),role_key,1,
 CASE role_key WHEN 'main' THEN 'shared' WHEN 'planner' THEN 'different-'||project_id
 WHEN 'worker' THEN 'same' ELSE 'ignored-slot' END,
 role_key<>'worker' OR project_id=1 FROM public.agent_roles;
 COMMIT;`); err != nil {
		t.Fatal(err)
	}
	upgraded, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	roles, err := upgraded.ListRoleModels(ctx)
	want := []RoleModel{{Key: "assistant", Version: 1, ThinkingDisabled: true}, {Key: "auto", Version: 1, ThinkingDisabled: true}, {Key: "goals", Version: 1, ThinkingDisabled: true}, {Key: "main", Version: 1, Model: "shared", Locked: true, ThinkingDisabled: true}, {Key: "memory", Version: 1, ThinkingDisabled: true}, {Key: "planner", Version: 1, ThinkingDisabled: true}, {Key: "research_planner", Version: 1, ThinkingDisabled: true}, {Key: "worker", Version: 1, ThinkingDisabled: true}}
	if err != nil || !slices.Equal(roles, want) {
		t.Fatalf("migration: %+v %v", roles, err)
	}
	var history int
	if err := pool.QueryRowContext(ctx, `SELECT count(*) FROM public.agent_versions WHERE model<>''`).Scan(&history); err != nil || history != 8 {
		t.Fatalf("history: %d %v", history, err)
	}
}

func TestGlobalRoleToolsAcrossDomains(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(s.SetInitialPassword(ctx, []byte("fixture")))
	// Global tools can be managed before the first project exists.
	check(s.SaveGlobalTools(ctx, "mainagent", 1, SessionTools{"Read", "mcp:1:example"}))
	if !errors.Is(s.SaveGlobalTools(ctx, "mainagent", 1, nil), ErrAegissStale) {
		t.Fatal("stale tool write")
	}
	if _, err := s.SaveRoleModels(ctx, []RoleModel{{Key: "main", Version: 1, Model: "chosen"}}); err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateProject(ctx, "A", "project-a")
	check(err)
	b, err := s.CreateProject(ctx, "B", "project-b")
	check(err)
	if !errors.Is(s.SaveSessionTools(ctx, a.ID, 1, "mainagent", SessionTools{"Bash"}), ErrInvalidChatAgent) {
		t.Fatal("domain write accepted for global role")
	}
	// Pre-upgrade per-domain restrictions on built-ins must have no effect.
	_, err = pool.ExecContext(ctx, `UPDATE projects SET session_tools='{"mainagent":["Bash"]}' WHERE id=$1`, a.ID)
	check(err)
	assertTools := func(p int64, agent string, want SessionTools) {
		t.Helper()
		got, err := s.EffectiveSessionTools(ctx, p, agent)
		check(err)
		if (got == nil) != (want == nil) || !slices.Equal(got, want) {
			t.Fatalf("project %d %s: got %#v want %#v", p, agent, got, want)
		}
	}
	assertTools(a.ID, "mainagent", SessionTools{"Read", "mcp:1:example"})
	assertTools(b.ID, "mainagent", SessionTools{"Read", "mcp:1:example"})
	assertTools(b.ID, "reviewer", nil)
	check(s.SaveGlobalTools(ctx, "mainagent", 2, SessionTools{}))
	assertTools(a.ID, "mainagent", SessionTools{})
	assertTools(b.ID, "mainagent", SessionTools{})
	check(s.SaveGlobalTools(ctx, "mainagent", 3, nil))
	assertTools(a.ID, "mainagent", nil)
	assertTools(b.ID, "mainagent", nil)
	if err := s.SaveGlobalTools(ctx, "reviewer", 1, nil); !errors.Is(err, ErrInvalidRoleModel) {
		t.Fatal("global write accepted for a domain agent")
	}
}

func TestGlobalRoleUpgradeFrom50(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err = pool.ExecContext(ctx, `
	DELETE FROM public.global_role_models WHERE role_key IN ('auto','assistant','goals','research_planner');
	ALTER TABLE public.global_role_models DROP COLUMN session_tools, DROP COLUMN tools_revision;
	UPDATE public.global_role_models SET model='existing',model_locked=true WHERE role_key='planner';
	`+approvalSchema53+`DELETE FROM public.schema_migrations WHERE version>=51;`); err != nil {
		t.Fatal(err)
	}
	s, err = OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.SaveRoleModels(ctx, []RoleModel{{Key: "planner", Version: 1, Model: "changed"}}); err != nil {
		t.Fatal(err)
	}
	role, err := s.GlobalRole(ctx, "goals")
	if err != nil || !role.Locked || role.Model != "existing" {
		t.Fatalf("goal migration %+v %v", role, err)
	}
}
