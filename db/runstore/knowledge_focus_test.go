package runstore

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestKnowledgeIdentityAndIntentRecall(t *testing.T) {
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
	project, err := s.CreateProject(ctx, "Research", "focus")
	check(err)
	p := project.ID
	enableTestRecall(t, ctx, s, p)
	form := func(subject, relation, body, category string, operations ...string) KnowledgeForm {
		return KnowledgeForm{Subject: subject, Kind: "product", Predicate: relation, Body: body, Category: category, Evidence: "reviewed", Scope: KnowledgeScope{Operations: operations}}
	}
	save := func(f KnowledgeForm) int64 {
		t.Helper()
		id, err := s.VerifyKnowledge(ctx, p, 0, f)
		check(err)
		return id
	}
	base := form("Falcon", "官网", "Falcon 官方入口为 falcon.example", "fact", "官网")
	base.Aliases = []string{"falcon.example", "Northwind Falcon"}
	identity := save(base)
	warning := form("Falcon", "同名风险", "Falcon Guard、Research Falcon 和 FalconPrint 是其他产品。", "warning", "官网", "身份确认")
	warning.DistinctNames = []string{"Falcon Guard", "Research Falcon", "FalconPrint"}
	warningID := save(warning)
	falconCount := save(form("Falcon", "功能更新计数", "按官网日志条目计数。", "convention", "功能更新", "发布"))
	for _, subject := range []string{"Peregrine", "Kestrel", "Merlin"} {
		save(form(subject, "官网", subject+" 官网", "fact", "官网"))
		save(form(subject, "发布计数", subject+" 统计发布条目", "convention", "功能更新", "发布"))
		save(form(subject, "文档更新", subject+" 统计文档日志", "convention", "文档更新"))
	}
	common := save(form("每周跟踪", "示意来源", "示意来源只检查可达性，按具体项目取证。", "lesson", "来源核对"))
	task, err := s.CreateExploration(ctx, p, nil, "", "对比 Falcon、Peregrine、Kestrel、Merlin 每周功能更新和官网", 1, 0)
	check(err)
	chat, err := s.CreateConversation(ctx, &p, "assistant", "chat", nil)
	check(err)
	type hit struct {
		ID      int64
		Subject string
		Reason  struct {
			FocusMatch bool `json:"focus_match"`
		}
	}
	read := func(reader *KnowledgeReader, q KnowledgeQuery) []hit {
		t.Helper()
		raw, err := s.Knowledge(ctx, p, q, reader)
		check(err)
		var result []hit
		check(json.Unmarshal(raw, &result))
		return result
	}
	conversation := func(q string) []hit {
		return read(&KnowledgeReader{Conversation: chat.ID, Role: "assistant", Context: q, Auto: true}, KnowledgeQuery{})
	}
	has := func(hits []hit, id int64) bool {
		return slices.ContainsFunc(hits, func(h hit) bool { return h.ID == id })
	}
	for _, q := range []string{"Falcon Guard 官网", "Research Falcon 发布", "FalconPrint 官网", "falcon guard 查询 Falcon Guard"} {
		if hits := conversation(q); has(hits, identity) || has(hits, warningID) || has(hits, falconCount) {
			t.Fatal("wrong identity", q, hits)
		}
		refs, err := s.KnowledgeReferences(ctx, p, q, nil)
		check(err)
		if slices.ContainsFunc(refs, func(ref KnowledgeReference) bool { return ref.Subject == "Falcon" }) {
			t.Fatal("wrong drafting reference", q, refs)
		}
	}
	for _, q := range []string{"Falcon 官网", "比较 Falcon Guard 和 Falcon", "Falcon Guard 与 Northwind Falcon", "查询 falcon.example", "比较 Research Falcon 和 Falcon", "Falcon Guard + FalconGuard + Falcon"} {
		if hits := conversation(q); !has(hits, identity) {
			t.Fatal("lost independent identity", q, hits)
		}
	}
	// A reviewed longer canonical name also resolves the shorter name, even if
	// the names have never been marked as distinct by hand.
	longer := save(form("Peregrine Cloud", "官网", "云产品", "fact", "官网"))
	hits := conversation("Peregrine Cloud 官网")
	if !has(hits, longer) || slices.ContainsFunc(hits, func(h hit) bool { return h.Subject == "Peregrine" }) {
		t.Fatal("longer name", hits)
	}
	worker := func(focus string) []hit {
		return read(&KnowledgeReader{Task: task.ID, Role: "worker", Focus: focus, Auto: true}, KnowledgeQuery{})
	}
	hits = worker("检查 Falcon 功能更新")
	if len(hits) < 3 || hits[0].ID != falconCount || !hits[0].Reason.FocusMatch || !has(hits, identity) {
		t.Fatal("worker priority", hits)
	}
	withBackground := func(title, detail string) []hit {
		return read(&KnowledgeReader{Task: task.ID, Role: "worker", Focus: title, FocusDetail: detail, Auto: true}, KnowledgeQuery{})
	}
	hits = withBackground("采集 Falcon 功能更新", "本期涉及 Falcon、Peregrine、Kestrel、Merlin；研究所有产品。")
	if len(hits) != 3 || hits[0].ID != falconCount || slices.ContainsFunc(hits, func(h hit) bool { return h.Subject != "Falcon" }) {
		t.Fatal("background diluted title", hits)
	}
	hits = withBackground("采集当期证据", "核对 Falcon 功能更新")
	if len(hits) != 3 || hits[0].ID != falconCount {
		t.Fatal("detail fallback", hits)
	}
	hits = withBackground("核验必填来源可访问性", "检查是否出现 Falcon、Peregrine、Kestrel 或 Merlin 的相关链接")
	if len(hits) == 0 || hits[0].ID != common {
		t.Fatal("generic source operation crowded out by background", hits)
	}
	hits = worker("比较 Falcon 和 Kestrel 的功能更新")
	if len(hits) < 2 || hits[0].Subject == hits[1].Subject || !hits[0].Reason.FocusMatch || !hits[1].Reason.FocusMatch {
		t.Fatal("comparison diversity", hits)
	}
	hits = worker("核对 Falcon Guard 官网")
	if has(hits, identity) || has(hits, warningID) || has(hits, falconCount) {
		t.Fatal("broad goal overrode local disambiguation", hits)
	}
	if hits := conversation("检查示意来源"); !has(hits, common) {
		t.Fatal("missing exact relation", hits)
	}
	// Explicit version lookups still work for a different intent.
	hits = read(&KnowledgeReader{Task: task.ID, Role: "worker", Context: "Falcon Guard", Focus: "Falcon Guard"}, KnowledgeQuery{ID: identity})
	if !has(hits, identity) {
		t.Fatal("explicit lookup", hits)
	}
	// Semantic retrieval is also filtered, even if an embedding strongly matches the wrong product.
	var raw json.RawMessage
	query := "Falcon Guard 官网"
	check(pool.QueryRowContext(ctx, knowledgeRecallSQL, p, query, "active", int64(0), int64(0), int64(0), int64(0), "context", query, knowledgeVector(query), "", 4, int64(0), chat.ID, "assistant", []int64{identity, warningID}, []float64{0.99, 0.98}, knowledgeTerms(query), knowledgeSignals(query), "", "", knowledgeVector(""), "", "", knowledgeVector(""), int64(0), int64(0)).Scan(&raw))
	var semanticHits []hit
	check(json.Unmarshal(raw, &semanticHits))
	if has(semanticHits, identity) || has(semanticHits, warningID) {
		t.Fatal("semantic bypass", semanticHits)
	}
	// Withdrawing the disambiguation evidence removes its entity-level filter.
	check(s.CloseKnowledge(ctx, p, warningID, false))
	if hits := conversation("Falcon Guard 官网"); !has(hits, identity) {
		t.Fatal("withdrawn identity metadata still active", hits)
	}
	var count int
	check(pool.QueryRowContext(ctx, "SELECT count(*) FROM knowledge_uses WHERE project_id=$1 AND reason->>'focus_match'='true'", p).Scan(&count))
	if count == 0 {
		t.Fatal("missing intent receipt")
	}
}

func TestDistinctNamesValidation(t *testing.T) {
	f := KnowledgeForm{Subject: "Example", Aliases: []string{"example.org"}, DistinctNames: []string{"Example Guard", " example guard "}, Predicate: "官网", Body: "示例", Evidence: "reviewed"}
	if err := f.Normalize(nil); err != nil || !slices.Equal(f.DistinctNames, []string{"Example Guard"}) {
		t.Fatal(f, err)
	}
	for _, name := range []string{"EXAMPLE", "example.org"} {
		bad := f
		bad.DistinctNames = []string{name}
		if err := bad.Normalize(nil); err == nil {
			t.Fatal("accepted contradictory name", name)
		}
	}
	f.ObjectDistinctNames = []string{"Unknown"}
	if err := f.Normalize(nil); err == nil {
		t.Fatal("accepted names without related entity")
	}
	f.ObjectDistinctNames = nil
	f.DistinctNames = []string{strings.Repeat("x", 97)}
	if err := f.Normalize(nil); err == nil {
		t.Fatal("accepted oversized name")
	}
}
