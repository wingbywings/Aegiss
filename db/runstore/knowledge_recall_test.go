package runstore

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestKnowledgeAliasValidation(t *testing.T) {
	f := KnowledgeForm{Subject: "Atlas", Predicate: "地区", Body: "EU", Evidence: "manual", Aliases: []string{"atlas", " Sales  Report ", "sales report", "secret"}}
	if err := f.Normalize(func(s string) string { return strings.ReplaceAll(s, "secret", "masked") }); err != nil || !slices.Equal(f.Aliases, []string{"Sales Report", "masked"}) {
		t.Fatal(f, err)
	}
	for _, bad := range [][]string{{""}, {"\x00"}, {strings.Repeat("字", 97)}, make([]string, 13)} {
		f.Aliases = bad
		if !errors.Is(f.Normalize(nil), ErrKnowledge) {
			t.Fatal("accepted invalid alias", bad)
		}
	}
	f.Aliases = nil
	f.ObjectAliases = []string{"orphan"}
	if !errors.Is(f.Normalize(nil), ErrKnowledge) {
		t.Fatal("accepted aliases without related entity")
	}
}

type recalledKnowledge struct {
	ID     int64
	Reason struct {
		Kind, Label string
		Semantic    float64
	}
}

func TestKnowledgeHybridRecall(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := OpenAegiss(ctx, dsn)
	check(err)
	defer s.Close()
	check(s.SetInitialPassword(ctx, []byte("fixture")))
	domain, err := s.CreateProject(ctx, "Memory", "hybrid")
	check(err)
	p := domain.ID
	settings := enableTestRecall(t, ctx, s, p)
	chat, err := s.CreateConversation(ctx, &p, "assistant", "chat", nil)
	check(err)
	r := &KnowledgeReader{Conversation: chat.ID, Role: "assistant", Auto: true}
	var idx *KnowledgeIndex
	get := func(text string) []recalledKnowledge {
		t.Helper()
		r.Context = text
		raw, err := s.Knowledge(ctx, p, KnowledgeQuery{Index: idx}, r)
		check(err)
		var rows []recalledKnowledge
		check(json.Unmarshal(raw, &rows))
		return rows
	}
	f := KnowledgeForm{Subject: "销售报表", Aliases: []string{"营收统计", "Sales Report"}, Object: "清算平台", ObjectAliases: []string{"结算系统"}, Predicate: "数据源", Body: "按退款后的实际成交额计算", Evidence: "private evidence", Applies: "prod"}
	save := func(f KnowledgeForm) int64 {
		t.Helper()
		id, err := s.VerifyKnowledge(ctx, p, 0, f)
		check(err)
		return id
	}
	id := save(f)
	for _, q := range []string{"prod 营收统计", "prod 结算系统", "prod SALES report"} {
		if hits := get(q); len(hits) != 1 || hits[0].Reason.Kind != "alias" {
			t.Fatalf("%s: %+v", q, hits)
		}
	}
	for _, q := range []string{"nonprod 营收统计", "prod preSales Report", "prod 这月卖了多少钱", "结算系统"} {
		if hits := get(q); len(hits) != 0 {
			t.Fatal(q, hits)
		}
	}
	link := save(KnowledgeForm{Subject: "下载服务", Object: "销售报表", Predicate: "导出", Body: "默认导出 CSV", Evidence: "owner"})
	if hits := get("prod 营收统计"); len(hits) != 2 {
		t.Fatal("alias did not reach linked entity", hits)
	}
	if hits := get("营收统计"); len(hits) != 0 {
		t.Fatal("alias escaped scope", hits)
	}
	check(s.CloseKnowledge(ctx, p, link, false))
	bridge := save(KnowledgeForm{Subject: "报表服务", Object: "数据仓库", Predicate: "使用", Body: "内部数据库", Evidence: "owner"})
	next := save(KnowledgeForm{Subject: "数据仓库", Predicate: "统计口径", Body: "统一统计口径", Evidence: "owner"})
	if hits := get("报表服务统计口径"); len(hits) != 2 || hits[1].ID != next || hits[1].Reason.Kind != "graph" {
		t.Fatal("graph neighbor", hits)
	}
	if hits := get("报表服务"); len(hits) != 1 {
		t.Fatal("unrelated neighbor", hits)
	}
	check(s.CloseKnowledge(ctx, p, bridge, false))
	check(s.CloseKnowledge(ctx, p, next, false))
	calls := 0
	idx = &KnowledgeIndex{ProjectID: p, Binding: "v1", Dimensions: 2, Embed: func(_ context.Context, input string) ([]float32, error) {
		calls++
		if strings.Contains(input, "private evidence") {
			t.Fatal("evidence sent")
		}
		if strings.Contains(input, "考勤") {
			return []float32{0, 1}, nil
		}
		return []float32{1, 0}, nil
	}}
	if hits := get("prod 营收统计"); len(hits) != 1 || calls != 0 {
		t.Fatal("missing extension fallback", hits, calls)
	}
	var available bool
	check(pool.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pg_available_extensions WHERE name='vector')").Scan(&available))
	if !available {
		t.Log("pgvector unavailable; checked basic mode")
		return
	}
	_, err = pool.ExecContext(ctx, "CREATE EXTENSION vector")
	check(err)
	check(s.EnsureKnowledgeVector(ctx))
	backfill := func() { t.Helper(); _, err := s.IndexKnowledge(ctx, idx, 0); check(err) }
	backfill()
	backfill()
	if calls != 1 {
		t.Fatal("unexpected indexing", calls)
	}
	if hits := get("prod 这月卖了多少钱"); len(hits) != 1 || hits[0].Reason.Kind != "semantic" || hits[0].Reason.Semantic != 1 {
		t.Fatal(hits)
	}
	uses, err := s.KnowledgeUses(ctx, p, id, 0)
	check(err)
	if strings.Contains(string(uses), "这月") || !strings.Contains(string(uses), "semantic") {
		t.Fatal(string(uses))
	}
	if len(get("这月卖了多少钱")) != 0 || len(get("prod 考勤")) != 0 {
		t.Fatal("scope or relevance bypass")
	}
	idx.Binding = "v2"
	if len(get("prod 这月卖了多少钱")) != 0 {
		t.Fatal("stale binding")
	}
	idx.Binding = "v1"
	idx.ProjectID++
	if len(get("prod 这月卖了多少钱")) != 0 {
		t.Fatal("cross-domain binding")
	}
	idx.ProjectID = p
	other := f
	other.Applies = "staging"
	other.Body = "按订单总额计算"
	other.Aliases = nil
	save(other)
	backfill()
	if len(get("prod staging 这月卖了多少钱")) != 0 {
		t.Fatal("conflicting scopes")
	}
	for i := range 5 {
		extra := KnowledgeForm{Subject: string(rune('A' + i)), Predicate: "格式", Body: "默认格式", Evidence: "manual"}
		save(extra)
	}
	backfill()
	if hits := get("prod 销售报表 营收统计"); len(hits) != 4 || hits[0].ID != id || hits[0].Reason.Kind != "entity" {
		t.Fatal("fusion", hits)
	}
	idx.Embed = func(context.Context, string) ([]float32, error) { return nil, errors.New("offline") }
	if hits := get("prod 营收统计"); len(hits) != 1 || hits[0].ID != id {
		t.Fatal("offline", hits)
	}
	if !idx.BackingOff() {
		t.Fatal("provider failure did not trigger backoff")
	}
	idx.retryAt.Store(0)
	idx.Embed = func(context.Context, string) ([]float32, error) {
		check(s.CloseKnowledge(ctx, p, id, false))
		return []float32{1, 0}, nil
	}
	for _, hit := range get("prod 营收统计") {
		if hit.ID == id {
			t.Fatal("withdrawn while embedding")
		}
	}
	settings.Recall = false
	_, err = s.SaveKnowledgeSettings(ctx, p, settings)
	check(err)
	idx.Embed = func(context.Context, string) ([]float32, error) {
		t.Fatal("disabled recall called embedding")
		return nil, nil
	}
	if len(get("prod 销售报表")) != 0 {
		t.Fatal("disabled")
	}
}

func TestKnowledgeRecallMigration(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := OpenAegiss(ctx, dsn)
	check(err)
	defer s.Close()
	check(s.SetInitialPassword(ctx, []byte("fixture")))
	domain, err := s.CreateProject(ctx, "Existing", "old-receipts")
	check(err)
	p := domain.ID
	// Legacy domains could have recall on without ever saving settings.
	_, err = pool.ExecContext(ctx, `DELETE FROM public.knowledge_settings WHERE project_id=$1`, p)
	check(err)
	chat, err := s.CreateConversation(ctx, &p, "assistant", "chat", nil)
	check(err)
	f := KnowledgeForm{Subject: "销售报表", Predicate: "格式", Body: "旧版记忆", Evidence: "人工确认"}
	id, err := s.VerifyKnowledge(ctx, p, 0, f)
	check(err)
	reader := &KnowledgeReader{Conversation: chat.ID, Role: "assistant", Auto: true, Context: f.Subject}
	_, err = s.Knowledge(ctx, p, KnowledgeQuery{}, reader)
	check(err)
	// Recreate the populated v46 tables before applying the new migration.
	_, err = pool.ExecContext(ctx, `
 ALTER TABLE public.knowledge_versions DROP COLUMN aliases, DROP COLUMN object_aliases;
 ALTER TABLE public.knowledge_uses DROP COLUMN reason;
 ALTER TABLE public.llm_profiles DROP COLUMN disabled;
 ALTER TABLE public.projects DROP COLUMN session_tools, DROP COLUMN session_tools_revision;
 DELETE FROM public.global_role_models WHERE role_key IN ('auto','assistant','goals','research_planner');
 ALTER TABLE public.global_role_models DROP COLUMN session_tools, DROP COLUMN tools_revision;
 `+approvalSchema53+`DELETE FROM public.schema_migrations WHERE version>=47`)
	check(err)
	upgraded, err := OpenAegiss(ctx, dsn)
	check(err)
	defer upgraded.Close()
	raw, err := upgraded.Knowledge(ctx, p, KnowledgeQuery{}, reader)
	check(err)
	if !strings.Contains(string(raw), f.Body) {
		t.Fatal(string(raw))
	}
	uses, err := upgraded.KnowledgeUses(ctx, p, id, 0)
	check(err)
	var receipts []struct{ Reason *struct{ Kind string } }
	check(json.Unmarshal(uses, &receipts))
	if len(receipts) != 2 || receipts[0].Reason == nil || receipts[0].Reason.Kind != "entity" || receipts[1].Reason != nil {
		t.Fatal(string(uses))
	}
	f.Aliases = []string{"营收统计"}
	next, err := upgraded.VerifyKnowledge(ctx, p, id, f)
	check(err)
	reader.Context = "营收统计"
	raw, err = upgraded.Knowledge(ctx, p, KnowledgeQuery{}, reader)
	check(err)
	var rows []recalledKnowledge
	check(json.Unmarshal(raw, &rows))
	if len(rows) != 1 || rows[0].ID != next || rows[0].Reason.Kind != "alias" {
		t.Fatal(string(raw))
	}
	f.Aliases = nil
	_, err = upgraded.VerifyKnowledge(ctx, p, next, f)
	check(err)
	raw, err = upgraded.Knowledge(ctx, p, KnowledgeQuery{}, reader)
	check(err)
	if string(raw) != "[]" {
		t.Fatal("superseded alias", string(raw))
	}
}
