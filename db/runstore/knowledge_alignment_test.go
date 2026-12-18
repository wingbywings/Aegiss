package runstore

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestKnowledgeOpenScope(t *testing.T) {
	now := time.Now()
	f := KnowledgeForm{Kind: "国产光刻胶批次", Subject: "样本", Predicate: "返工后的黏度下限", Body: "来自业务的限定描述", Evidence: "签字", Scope: KnowledgeScope{TaskTypes: []string{"质控", " QC ", "qc"}, RequireAny: []string{"prod", "生产"}}}
	if err := f.Normalize(nil); err != nil || f.Kind != "国产光刻胶批次" || f.Predicate != "返工后的黏度下限" || !slices.Equal(f.Scope.TaskTypes, []string{"qc", "质控"}) {
		t.Fatal(f, err)
	}
	for _, bad := range []KnowledgeScope{
		{RequireAny: []string{"prod"}, Exclude: []string{" PROD "}},
		{RequireAll: []string{"甲"}, Exclude: []string{"甲"}},
		{Operations: []string{strings.Repeat("a", 97)}},
		{Scenarios: make([]string, 13)},
	} {
		f.Scope = bad
		if !errors.Is(f.Normalize(nil), ErrKnowledge) {
			t.Fatal(bad)
		}
	}
	f.Scope = KnowledgeScope{}
	f.StartsAt, f.ExpiresAt = &now, &now
	if !errors.Is(f.Normalize(nil), ErrKnowledge) {
		t.Fatal("inverted dates")
	}
}

func TestKnowledgeAlignmentAndScope(t *testing.T) {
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
	a, err := s.CreateProject(ctx, "A", "align-a")
	check(err)
	b, err := s.CreateProject(ctx, "B", "align-b")
	check(err)
	enableTestRecall(t, ctx, s, a.ID)
	enableTestRecall(t, ctx, s, b.ID)
	chat, err := s.CreateConversation(ctx, &a.ID, "assistant", "chat", nil)
	check(err)
	save := func(f KnowledgeForm) int64 {
		t.Helper()
		id, e := s.VerifyKnowledge(ctx, a.ID, 0, f)
		check(e)
		return id
	}
	r := &KnowledgeReader{Conversation: chat.ID, Role: "assistant", Auto: true}
	read := func(text string, q KnowledgeQuery) []recalledKnowledge {
		t.Helper()
		r.Context = text
		raw, e := s.Knowledge(ctx, a.ID, q, r)
		check(e)
		var out []recalledKnowledge
		check(json.Unmarshal(raw, &out))
		return out
	}
	scope := KnowledgeScope{RequireAll: []string{"prod"}, RequireAny: []string{"海外", "国外", "overseas"}, Exclude: []string{"国内", "domestic"}, TaskTypes: []string{"report_generation"}, Operations: []string{"export"}}
	f := KnowledgeForm{Subject: "销售报表", Kind: "report", Aliases: []string{"Sales Report"}, Predicate: "计算方法", Body: "扣除退款", Evidence: "敏感依据", Scope: scope}
	id := save(f)
	g := f
	g.Kind = "报表"
	g.Subject = "Sales Report"
	g.Predicate = "calculation_method"
	g.Aliases = nil
	aligned, err := s.PreviewKnowledge(ctx, a.ID, 0, g)
	check(err)
	if aligned.Form.Subject != f.Subject || aligned.Form.Predicate != f.Predicate || !strings.Contains(string(aligned.Matches), "duplicate") {
		t.Fatalf("preview: %+v %s", aligned.Form, aligned.Matches)
	}
	refs, err := s.KnowledgeReferences(ctx, a.ID, "prod overseas Sales Report", func(v string) string { return strings.ReplaceAll(v, "扣除", "***") })
	check(err)
	if len(refs) != 1 || refs[0].Body != "***退款" || refs[0].Alias != "Sales Report" {
		t.Fatal(refs)
	}
	for _, tc := range []struct {
		p    int64
		text string
	}{{a.ID, "Sales Report"}, {a.ID, "国内 prod Sales Report"}, {b.ID, "prod overseas Sales Report"}} {
		refs, e := s.KnowledgeReferences(ctx, tc.p, tc.text, nil)
		check(e)
		if len(refs) > 0 {
			t.Fatal("reference escaped domain or conditions")
		}
	}
	receipts, e := s.KnowledgeUses(ctx, a.ID, id, 0)
	check(e)
	if string(receipts) != "[]" {
		t.Fatal("draft lookup created usage")
	}
	copyID := save(g)
	var n int
	check(pool.QueryRowContext(ctx, "SELECT count(DISTINCT subject_id) FROM knowledge_versions WHERE project_id=$1", a.ID).Scan(&n))
	if n != 1 {
		t.Fatal("alias produced a second entity")
	}
	issues, err := s.KnowledgeReviewIssues(ctx, a.ID, 0)
	check(err)
	if !strings.Contains(string(issues), "duplicate") {
		t.Fatal(string(issues))
	}
	for _, tc := range []struct {
		q    string
		want int
	}{
		{"prod 海外销售报表", 1}, {"prod 国外销售报表", 1}, {"export overseas Sales Report prod", 1},
		{"prod 销售报表", 0}, {"海外销售报表", 0}, {"nonprod overseas Sales Report", 0}, {"prod 海外国内销售报表", 0}, {"prod domestic overseas Sales Report", 0},
	} {
		if hits := read(tc.q, KnowledgeQuery{}); len(hits) != tc.want {
			t.Fatalf("%s: %+v", tc.q, hits)
		}
	}
	receipts, e = s.KnowledgeUses(ctx, a.ID, copyID, 0)
	check(e)
	if !strings.Contains(string(receipts), "report_generation") || !strings.Contains(string(receipts), "export") || strings.Contains(string(receipts), "敏感依据") {
		t.Fatal(string(receipts))
	}
	r.Auto = false
	if len(read("国内", KnowledgeQuery{ID: id, Query: "prod overseas Sales Report"})) != 0 {
		t.Fatal("query bypass")
	}
	r.Auto = true
	check(s.CloseKnowledge(ctx, a.ID, copyID, false))
	h := f
	h.Scope = KnowledgeScope{RequireAll: []string{"prod", "旅游"}}
	h.Body = "另一个口径"
	h.Predicate = "calculation_method"
	save(h)
	if len(read("prod 海外旅游销售报表", KnowledgeQuery{})) != 0 || len(read("prod 旅游销售报表", KnowledgeQuery{})) != 1 {
		t.Fatal("overlapping conditions")
	}
	future := time.Now().Add(time.Hour)
	h.StartsAt = &future
	h.Body = "未来口径"
	save(h)
	if len(read("prod 旅游销售报表", KnowledgeQuery{})) != 1 {
		t.Fatal("future version blocked current rule")
	}
	h = f
	h.Body = "冲突"
	h.Predicate = "计算方式"
	save(h)
	if len(read("prod 海外销售报表", KnowledgeQuery{})) != 0 {
		t.Fatal("equivalent relation missed conflict")
	}
}

func TestKnowledgeRankingAndAmbiguity(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, e := OpenAegiss(ctx, dsn)
	check(e)
	defer s.Close()
	check(s.SetInitialPassword(ctx, []byte("fixture")))
	a, e := s.CreateProject(ctx, "A", "roles")
	check(e)
	enableTestRecall(t, ctx, s, a.ID)
	task, e := s.CreateExploration(ctx, a.ID, nil, "", "Orion", 1, 0)
	check(e)
	role := func(name, text string) int64 {
		t.Helper()
		raw, e := s.Knowledge(ctx, a.ID, KnowledgeQuery{}, &KnowledgeReader{Task: task.ID, Role: name, Context: text, Auto: true})
		check(e)
		var rows []recalledKnowledge
		check(json.Unmarshal(raw, &rows))
		if len(rows) < 2 {
			t.Fatal(string(raw))
		}
		return rows[0].ID
	}
	f := KnowledgeForm{Subject: "Orion", Kind: "自定义业务对象", Body: "说明", Predicate: "A", Category: "decision", Evidence: "owner", Aliases: []string{"共享别名"}}
	decision, e := s.VerifyKnowledge(ctx, a.ID, 0, f)
	check(e)
	f.Category = "fact"
	f.Predicate = "B"
	f.Scope.TaskTypes = []string{"data_analysis"}
	fact, e := s.VerifyKnowledge(ctx, a.ID, 0, f)
	check(e)
	if role("planner", "") != decision || role("worker", "") != fact || role("planner", "分析") != fact {
		t.Fatal("role or task ranking")
	}
	f.Subject = "Other"
	_, e = s.VerifyKnowledge(ctx, a.ID, 0, f)
	check(e)
	f.Subject = "共享别名"
	f.Aliases = nil
	x, e := s.PreviewKnowledge(ctx, a.ID, 0, f)
	check(e)
	if x.Form.Subject != f.Subject || !strings.Contains(string(x.Matches), "ambiguous") {
		t.Fatal("merged ambiguous alias")
	}
	issues, e := s.KnowledgeReviewIssues(ctx, a.ID, 0)
	check(e)
	if !strings.Contains(string(issues), "ambiguous") {
		t.Fatal(string(issues))
	}
	chat, e := s.CreateConversation(ctx, &a.ID, "assistant", "chat", nil)
	check(e)
	rows, e := s.Knowledge(ctx, a.ID, KnowledgeQuery{}, &KnowledgeReader{Conversation: chat.ID, Role: "assistant", Context: "共享别名", Auto: true})
	check(e)
	if string(rows) != "[]" {
		t.Fatal("ambiguous alias alone caused recall", string(rows))
	}
}

// Exercise the actual migration sequence against a populated pre-alignment store.
func TestKnowledgeAlignmentMigration(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	conn, err := pool.Conn(ctx)
	check(err)
	defer conn.Close()
	files, err := fs.Glob(migrations, "migrations/*.sql")
	check(err)
	for i, file := range files[:47] {
		data, err := migrations.ReadFile(file)
		check(err)
		check(applyAegissMigration(ctx, conn, i+1, fmt.Sprintf("%x", sha256.Sum256(data)), string(data), nil))
	}
	_, err = conn.ExecContext(ctx, `
 INSERT INTO public.projects(name,kind) VALUES ('Old','standard'),('Other','standard');
 INSERT INTO public.knowledge_entities(project_id,kind,label,canonical)
 VALUES (1,'服务','G','g'),(1,'service','G','g'),(2,'service','G','g');
 INSERT INTO public.knowledge_versions(project_id,subject_id,predicate,category,body,evidence,state,aliases)
 VALUES(1,1,'数据源','fact','A','first','verified',ARRAY['G1']),
       (1,2,'data_source','fact','B','second','verified',ARRAY['G2']),
       (2,3,'data_source','fact','C','third','verified',ARRAY['G3']);
 INSERT INTO public.knowledge_audit_settings(project_id,manual,scan_hour,week_day,daily_limit)
 VALUES(1,true,8,5,42),(2,false,2,0,50);
 INSERT INTO public.knowledge_audit_pairs(project_id,hi,lo,kind,reason,suggestion,confidence,dismissed_at)
 VALUES(1,2,1,'duplicate','prior','review',80,now());`)
	check(err)
	s, err := OpenAegiss(ctx, dsn)
	check(err)
	defer s.Close()
	cfg, err := s.AuditSettings(ctx, 1)
	check(err)
	if !cfg.Manual || !cfg.AIEnabled || cfg.Hour != 8 || cfg.WeekDay != 5 || cfg.DailyLimit != 42 {
		t.Fatal(cfg)
	}
	disabled, err := s.AuditSettings(ctx, 2)
	check(err)
	if disabled.AIEnabled {
		t.Fatal("migration enabled AI without previous triggers")
	}
	var retained bool
	check(pool.QueryRowContext(ctx, `SELECT ai_checked AND dismissed_at IS NOT NULL AND reason='prior' FROM knowledge_audit_pairs WHERE project_id=1 AND hi=2 AND lo=1`).Scan(&retained))
	if !retained {
		t.Fatal("lost audit decision on upgrade")
	}
	var conflicts, originals, other int
	check(pool.QueryRowContext(ctx, `SELECT count(*) FROM public.knowledge_live WHERE project_id=1 AND status='conflict' AND subject_id=1 AND scope='{}'`).Scan(&conflicts))
	check(pool.QueryRowContext(ctx, `SELECT count(*) FROM public.knowledge_versions WHERE id=2 AND subject_id=2 AND aliases=ARRAY['G2'] AND evidence='second'`).Scan(&originals))
	check(pool.QueryRowContext(ctx, `SELECT count(*) FROM public.knowledge_live WHERE project_id=2 AND status='active' AND subject_id=3`).Scan(&other))
	if conflicts != 2 || originals != 1 || other != 1 {
		t.Fatal(conflicts, originals, other)
	}
	check(s.CloseKnowledge(ctx, 1, 2, false))
	raw, err := s.Knowledge(ctx, 1, KnowledgeQuery{Query: "G1"}, nil)
	check(err)
	if !strings.Contains(string(raw), "first") {
		t.Fatal(string(raw))
	}
}
