package runstore

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/wingbywings/Aegiss/skills"
	"io/fs"
	"testing"
)

func builtinCount(t *testing.T) int {
	t.Helper()
	c, err := skills.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	return len(c)
}
func TestGlobalSkillBindings(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := OpenAegiss(ctx, dsn)
	must(err)
	defer s.Close()
	must(s.SetInitialPassword(ctx, []byte("test-hash")))
	panel, err := s.SkillSelection(ctx, 0, "worker")
	must(err)
	if panel.Revision != 1 || len(panel.Items) != 1 || !panel.Items[0].Bound || panel.Items[0].Name != "playwright-cli" {
		t.Fatal(panel)
	}
	id := panel.Items[0].ID
	check := func(p int64, key string, conv int64, n int) {
		t.Helper()
		got, err := s.AgentSkills(ctx, p, key, conv)
		must(err)
		if len(got) != n {
			t.Fatalf("project %d agent %s conversation %d: %d skills, want %d", p, key, conv, len(got), n)
		}
	}
	check(0, "worker", 0, 1)
	for _, bad := range [][]int64{nil, {id, id}, {id + 1}} {
		if err = s.SaveSkillSelection(ctx, 0, "worker", 1, bad); !errors.Is(err, ErrInvalidSkillGrant) {
			t.Fatal(bad, err)
		}
	}
	must(s.SaveSkillSelection(ctx, 0, "worker", 1, []int64{id}))
	if err = s.SaveSkillSelection(ctx, 0, "worker", 1, []int64{}); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	builtin, err := s.EnabledBuiltinSkill(ctx, 0, AgentRole{Kind: "worker", Key: "worker.1"}, "playwright-cli")
	must(err)
	if _, ok := builtin.BuiltinPackage(); !ok {
		t.Fatal("missing embedded archive")
	}
	a, err := s.CreateProject(ctx, "A", fmtUniqueKey("a"))
	must(err)
	b, err := s.CreateProject(ctx, "B", fmtUniqueKey("b"))
	must(err)
	if _, err = s.EnabledBuiltinSkill(ctx, a.ID, AgentRole{Kind: "worker", Key: "worker.1"}, "playwright-cli"); err != nil {
		t.Fatalf("expected project inheriting global grant to allow playwright-cli: %v", err)
	}
	policy, err := s.ProjectSkillPolicy(ctx, a.ID)
	must(err)
	policy.Allowed = []string{}
	must(s.SaveProjectSkillPolicy(ctx, a.ID, policy))
	if _, err = s.EnabledBuiltinSkill(ctx, a.ID, AgentRole{Kind: "worker", Key: "worker.1"}, "playwright-cli"); err == nil {
		t.Fatal("expected restricted project skill policy to block EnabledBuiltinSkill")
	}
	if _, err = s.EnabledBuiltinSkill(ctx, b.ID, AgentRole{Kind: "worker", Key: "worker.1"}, "playwright-cli"); err != nil {
		t.Fatalf("expected unrestricted project B to keep playwright-cli: %v", err)
	}
	policy.Revision++
	policy.Allowed = nil
	must(s.SaveProjectSkillPolicy(ctx, a.ID, policy))
	custom := ChatAgent{Key: "review", Name: "Review", Prompt: "Review"}
	for _, p := range []int64{a.ID, b.ID} {
		check(p, "worker", 0, 1)
		check(p, "planner", 0, 0)
		_, err = s.SaveChatAgent(ctx, p, custom, true)
		must(err)
	}
	must(s.SaveSkillSelection(ctx, a.ID, custom.Key, 1, []int64{id}))
	conv, err := s.CreateConversation(ctx, &a.ID, custom.Key, "test", nil)
	must(err)
	check(a.ID, custom.Key, conv.ID, 1)
	check(b.ID, custom.Key, 0, 0)
	check(a.ID, "worker", conv.ID, 0)
	must(s.DeleteChatAgent(ctx, a.ID, custom.Key))
	_, err = s.SaveChatAgent(ctx, a.ID, custom, true)
	must(err)
	check(a.ID, custom.Key, 0, 0)
	must(s.SaveSkillSelection(ctx, a.ID, custom.Key, 1, []int64{id}))
	check(a.ID, custom.Key, conv.ID, 0)
	_, err = s.ReviewSkillCandidate(ctx, id, builtin.ReviewRevision, builtin.SHA256, "revoked")
	must(err)
	check(a.ID, "worker", 0, 0)
	check(b.ID, "worker", 0, 0)
	if err = s.SaveSkillSelection(ctx, 0, "planner", 1, []int64{id}); !errors.Is(err, ErrInvalidSkillGrant) {
		t.Fatal(err)
	}
	must(s.SaveSkillSelection(ctx, 0, "worker", 2, []int64{}))
	reopened, err := OpenAegiss(ctx, dsn)
	must(err)
	defer reopened.Close()
	items, err := reopened.ListSkillCandidates(ctx, 0, 10)
	must(err)
	if len(items) != builtinCount(t) || items[0].ID != id || items[0].ReviewState != "revoked" {
		t.Fatal(items)
	}
}

func TestMigrateGlobalSkills(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	// Construct the real v58 schema. Rewinding only selected tables of the
	// latest schema replays unrelated, non-idempotent migrations.
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for i, path := range files[:58] {
		data, e := migrations.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		if e = applyAegissMigration(ctx, conn, i+1, fmt.Sprintf("%x", sha256.Sum256(data)), string(data), nil); e != nil {
			t.Fatal(e)
		}
	}
	_, err = pool.ExecContext(ctx, `
 INSERT INTO public.projects(name,kind) VALUES ('a','standard'),('b','standard');
 INSERT INTO public.skill_candidates(project_id,archive_sha256,manifest,review_state,visible_agents)
 SELECT id,repeat('a',64),'{"name":"playwright-cli","version":"3"}','enabled','["worker"]' FROM public.projects;
 INSERT INTO public.uploads(project_id,path,sha256,size_bytes) SELECT id,'skill.zip',repeat(id::text,64),1 FROM public.projects;
 INSERT INTO public.skill_candidates(project_id,upload_id,archive_sha256,manifest,review_state)
 SELECT project_id,id,sha256,'{"name":"same"}','enabled' FROM public.uploads;`)
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	items, err := s.ListSkillCandidates(ctx, 0, 10)
	if err != nil || len(items) != builtinCount(t)+2 || !items[0].Builtin || items[1].ReviewState != "revoked" || items[2].ReviewState != "revoked" {
		t.Fatal(items, err)
	}
	for i := int64(1); i <= 2; i++ {
		if err = s.RecordReactSkillUse(ctx, i, i, "playwright-cli", "worker", "test"); err != nil {
			t.Fatal(err)
		}
	}
	stats, events, err := s.GlobalSkillUsage(ctx)
	if err != nil || stats[1].Calls != 2 || len(events) != 2 || events[0].SkillID != 1 || events[1].SkillID != 1 {
		t.Fatal(stats, events, err)
	}
	granted, err := s.AgentSkills(ctx, 1, "worker", 0)
	if err != nil || len(granted) != 0 {
		t.Fatal(granted, err)
	}
}

func TestBuiltinUpgradeKeepsRevokedAccess(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SaveSkillSelection(ctx, 0, "worker", 1, []int64{}); err != nil {
		t.Fatal(err)
	}
	var id, revision int64
	err = pool.QueryRowContext(ctx, `UPDATE public.skill_candidates
        SET manifest=jsonb_set(manifest,'{version}','"3"'),archive_sha256=repeat('f',64)
        WHERE manifest->>'name'='playwright-cli' RETURNING id,review_revision`).Scan(&id, &revision)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		reopened, err := OpenAegiss(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer reopened.Close()
		items, err := reopened.ListSkillCandidates(ctx, 0, 10)
		if err != nil || len(items) != builtinCount(t) || items[0].ID != id || items[0].Manifest.Version != "4" || int64(items[0].ReviewRevision) != revision+1 {
			t.Fatal(items, err)
		}
		if _, ok := items[0].BuiltinPackage(); !ok {
			t.Fatal("upgrade did not install the current package")
		}
		panel, err := reopened.SkillSelection(ctx, 0, "worker")
		if err != nil || len(panel.Items) != 1 || panel.Items[0].Bound || panel.Revision != 2 {
			t.Fatal(panel, err)
		}
	}
}

func TestBuiltinPolymarketUpgradeFromV2(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var id, revision int64
	err = pool.QueryRowContext(ctx, `UPDATE public.skill_candidates
        SET manifest=jsonb_set(manifest,'{version}','"2"'),archive_sha256=repeat('e',64),review_state='enabled'
        WHERE manifest->>'name'='polymarket' AND upload_id IS NULL AND archive IS NULL AND merged_into IS NULL
        RETURNING id,review_revision`).Scan(&id, &revision)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.GetSkillCandidate(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Manifest.Version != "5" {
		t.Fatalf("polymarket version = %q, want 5", got.Manifest.Version)
	}
	if got.ReviewState != "enabled" {
		t.Fatalf("polymarket review_state = %q, want enabled", got.ReviewState)
	}
	if int64(got.ReviewRevision) != revision+1 {
		t.Fatalf("polymarket review_revision = %d, want %d", got.ReviewRevision, revision+1)
	}
	if _, ok := got.BuiltinPackage(); !ok {
		t.Fatal("upgrade did not install the current polymarket package")
	}
}

func TestBuiltinPredictionArbitrageUpgradeFromV2(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var id, revision int64
	err = pool.QueryRowContext(ctx, `UPDATE public.skill_candidates
        SET manifest=jsonb_set(manifest,'{version}','"2"'),archive_sha256=repeat('f',64),review_state='enabled'
        WHERE manifest->>'name'='prediction-arbitrage' AND upload_id IS NULL AND archive IS NULL AND merged_into IS NULL
        RETURNING id,review_revision`).Scan(&id, &revision)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.GetSkillCandidate(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Manifest.Version != "3" {
		t.Fatalf("prediction-arbitrage version = %q, want 3", got.Manifest.Version)
	}
	if got.ReviewState != "enabled" {
		t.Fatalf("prediction-arbitrage review_state = %q, want enabled", got.ReviewState)
	}
	if int64(got.ReviewRevision) != revision+1 {
		t.Fatalf("prediction-arbitrage review_revision = %d, want %d", got.ReviewRevision, revision+1)
	}
	if _, ok := got.BuiltinPackage(); !ok {
		t.Fatal("upgrade did not install the current prediction-arbitrage package")
	}
}
