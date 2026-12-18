package runstore

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAuditSchedules(t *testing.T) {
	now := time.Date(2026, 12, 13, 2, 0, 0, 0, auditZone)
	if nextAudit(now.UTC(), 2, -1) != now.Add(24*time.Hour) || nextAudit(now, 2, 0) != now.Add(7*24*time.Hour) || nextAudit(now, 3, 0) != now.Add(time.Hour) {
		t.Fatal("incorrect UTC+8 boundary")
	}
}

func TestKnowledgeAudits(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	s, err := OpenAegiss(ctx, dsn)
	check(err)
	defer s.Close()
	check(s.SetInitialPassword(ctx, []byte("test")))
	a, err := s.CreateProject(ctx, "A", "audit1")
	check(err)
	other, err := s.CreateProject(ctx, "B", "audit2")
	check(err)
	p := a.ID
	memory := enableTestRecall(t, ctx, s, p)
	add := func(project, prior int64, subject string) int64 {
		t.Helper()
		id, e := s.VerifyKnowledge(ctx, project, prior, KnowledgeForm{Subject: subject, Predicate: "rule", Body: subject + " rule", Evidence: "owner"})
		check(e)
		return id
	}
	one := add(p, 0, "one")
	two := add(p, 0, "two")
	foreign := add(other.ID, 0, "foreign")
	cfg, err := s.AuditSettings(ctx, p)
	check(err)
	if cfg.Manual || cfg.Daily || cfg.Weekly || cfg.OnChange {
		t.Fatal(cfg)
	}
	if _, err = s.QueueAudit(ctx, p, 0); !errors.Is(err, ErrAuditDisabled) {
		t.Fatal(err)
	}
	save := func() { t.Helper(); cfg, err = s.SaveAuditSettings(ctx, p, cfg); check(err) }
	cfg.AIEnabled = true
	cfg.Manual = true
	cfg.Daily = true
	cfg.DailyLimit = 1
	save()
	if _, err = s.SaveAuditSettings(ctx, p, AuditSettings{DailyLimit: 4}); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	if _, err = s.QueueAudit(ctx, p, foreign); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	three := add(p, 0, "three")
	claim := func(n int) *AuditBatch {
		t.Helper()
		batch, e := s.ClaimAudit(ctx, time.Minute)
		check(e)
		if n == 0 && batch == nil {
			return nil
		}
		if batch == nil || len(batch.Pairs) != n || batch.Project != p {
			t.Fatalf("wanted %d, got %+v", n, batch)
		}
		return batch
	}
	results := func(b *AuditBatch) []AuditResult {
		var out []AuditResult
		for _, x := range b.Pairs {
			out = append(out, AuditResult{Hi: x.Hi.ID, Lo: x.Lo.ID, Kind: "none"})
		}
		return out
	}
	claim(0)
	check(s.ScheduleAudits(ctx, time.Now().Add(25*time.Hour)))
	b := claim(2)
	if b.Pairs[0].Hi.ID != three || b.Pairs[0].Lo.ID != one || b.Pairs[1].Lo.ID != two {
		t.Fatal(b)
	}
	r := results(b)
	r[0].Kind = "conflict"
	r[0].Reason = "contradiction"
	check(s.CompleteAudit(ctx, b, r))
	overview := func() string {
		t.Helper()
		raw, e := s.AuditOverview(ctx, p, 0, 0)
		check(e)
		return string(raw)
	}
	if o := overview(); !strings.Contains(o, "contradiction") || strings.Contains(o, "foreign") {
		t.Fatal(o)
	}
	if err = s.DismissAudit(ctx, other.ID, three, one); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	check(s.DismissAudit(ctx, p, three, one))
	if strings.Contains(overview(), "contradiction") {
		t.Fatal("dismissal ignored")
	}
	_, err = s.QueueAudit(ctx, p, one)
	check(err)
	claim(0) // daily cap
	cfg.DailyLimit = 50
	cfg.TokenLimit = 100
	save()
	claim(0) // estimated token budget
	cfg.TokenLimit = 0
	cfg.Weekly = true
	cfg.Daily = false
	save()
	b = claim(1)
	if b.Pairs[0].Hi.ID != two {
		t.Fatal("dismissed pair resubmitted")
	}
	cfg.Manual = false
	save()
	if err = s.CompleteAudit(ctx, b, results(b)); !errors.Is(err, ErrAegissStale) {
		t.Fatal("accepted cancelled model response", err)
	}
	future := time.Now().Add(8 * 24 * time.Hour)
	check(s.ScheduleAudits(ctx, future))
	check(s.ScheduleAudits(ctx, future))
	b = claim(1)
	check(s.CompleteAudit(ctx, b, results(b)))
	claim(0)
	cfg.OnChange = true
	save()
	four := add(p, 0, "four")
	b = claim(3)
	claim(0)
	check(s.FailAudit(ctx, b))
	_, err = pool.ExecContext(ctx, "UPDATE knowledge_audit_runs SET ready_at=now() WHERE state='queued'")
	check(err)
	b = claim(3)
	five := add(p, four, "five")
	check(s.CompleteAudit(ctx, b, results(b)))
	b = claim(3)
	if b.Pairs[0].Hi.ID != five {
		t.Fatal(b)
	}
	check(s.CompleteAudit(ctx, b, results(b)))
	cfg.OnChange = false
	cfg.Manual = true
	save()
	add(p, 0, "six")
	_, err = s.QueueAudit(ctx, p, 0)
	check(err)
	b = claim(5)
	check(s.CompleteAudit(ctx, b, results(b)))
	b = claim(4) // 5 active entries, one dismissed pair
	check(s.CompleteAudit(ctx, b, results(b)))
	claim(0)
	var total int
	check(pool.QueryRowContext(ctx, "SELECT count(*) FROM knowledge_audit_pairs WHERE project_id=$1", p).Scan(&total))
	if total != 10 {
		t.Fatal("missing or stale pairs", total)
	}

	// A graph neighbor with a high ID should be included in the first
	// change batch even when the other versions predate it.
	add(p, 0, "seven")
	neighbor := add(p, 0, "database")
	cfg.OnChange = true
	save()
	anchor, e := s.VerifyKnowledge(ctx, p, 0, KnowledgeForm{Subject: "new", Predicate: "uses", Object: "database", Body: "read only", Evidence: "owner"})
	check(e)
	b = claim(5)
	if b.Pairs[0].Hi.ID != anchor || b.Pairs[0].Lo.ID != neighbor {
		t.Fatal("graph neighbor not prioritized")
	}
	check(s.CompleteAudit(ctx, b, results(b)))
	b = claim(2)
	check(s.CompleteAudit(ctx, b, results(b)))
	claim(0)

	// The master switch cancels in-flight and queued work without erasing
	// trigger preferences, schedules, budgets or existing findings.
	cfg.Daily = true
	save()
	_, err = s.QueueAudit(ctx, p, 0)
	check(err)
	b = claim(5)
	add(p, 0, "queued")
	memory.Recall = false
	memory, err = s.SaveKnowledgeSettings(ctx, p, memory)
	check(err)
	if err = s.CompleteAudit(ctx, b, results(b)); !errors.Is(err, ErrAegissStale) {
		t.Fatalf("accepted result after disabling recall: %v", err)
	}
	check(s.FailAudit(ctx, b))
	if _, err = s.QueueAudit(ctx, p, 0); !errors.Is(err, ErrMemoryDisabled) {
		t.Fatalf("manual check with recall off: %v", err)
	}
	if _, err = s.SaveAuditSettings(ctx, p, cfg); !errors.Is(err, ErrMemoryDisabled) {
		t.Fatalf("changed audit settings with recall off: %v", err)
	}
	var status struct{ Enabled, Manual bool }
	check(json.Unmarshal([]byte(overview()), &status))
	if status.Enabled || status.Manual {
		t.Fatal("off domain offers semantic checks")
	}
	add(p, 0, "no trigger")
	_, err = pool.ExecContext(ctx, `UPDATE knowledge_audit_settings SET daily_at=now()-interval '1 day',
 weekly_at=now()-interval '1 day' WHERE project_id=$1`, p)
	check(err)
	check(s.ScheduleAudits(ctx, time.Now()))
	check(pool.QueryRowContext(ctx, `SELECT count(*) FROM knowledge_audit_runs WHERE project_id=$1
 AND (state IN ('queued','running') OR lease IS NOT NULL)`, p).Scan(&total))
	if total != 0 {
		t.Fatal("unfinished checks with recall off", total)
	}
	// Simulate an old instance that queued work before the master switch existed.
	_, err = pool.ExecContext(ctx, `INSERT INTO knowledge_audit_runs(project_id,origin,upper_id)
 SELECT $1,'manual',max(id) FROM knowledge_versions WHERE project_id=$1`, p)
	check(err)
	claim(0)
	memory.Recall = true
	_, err = s.SaveKnowledgeSettings(ctx, p, memory)
	check(err)
	saved, err := s.AuditSettings(ctx, p)
	check(err)
	if saved != cfg {
		t.Fatalf("changed preferences: %+v", saved)
	}
	check(s.ScheduleAudits(ctx, time.Now()))
	claim(0)
	add(p, 0, "resumed")
	claim(5)
}

func TestMemoryQualityChecks(t *testing.T) {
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
	check(s.SetInitialPassword(ctx, []byte("test")))
	project, err := s.CreateProject(ctx, "Quality", "quality")
	check(err)
	p := project.ID
	enableTestRecall(t, ctx, s, p)
	cfg, err := s.AuditSettings(ctx, p)
	check(err)
	if cfg.AIEnabled {
		t.Fatal("AI must be opt-in")
	}
	save := func() { t.Helper(); cfg, err = s.SaveAuditSettings(ctx, p, cfg); check(err) }
	add := func(subject, body string) int64 {
		t.Helper()
		id, e := s.VerifyKnowledge(ctx, p, 0, KnowledgeForm{Subject: subject, Predicate: "rule", Body: body, Evidence: "owner"})
		check(e)
		return id
	}
	claim := func(n int) *AuditBatch {
		t.Helper()
		b, e := s.ClaimAudit(ctx, time.Minute)
		check(e)
		if n == 0 && b == nil {
			return nil
		}
		if b == nil || len(b.Pairs) != n {
			t.Fatalf("want %d pairs, got %+v", n, b)
		}
		return b
	}
	type finding struct {
		Hi, Lo  int64
		Local   string `json:"local_kind"`
		Checked bool   `json:"ai_checked"`
		Kind    string
	}
	overview := func(want, calls int) []finding {
		t.Helper()
		raw, e := s.AuditOverview(ctx, p, 0, 0)
		check(e)
		var view struct {
			Calls    int
			Findings []finding
		}
		check(json.Unmarshal(raw, &view))
		if len(view.Findings) != want || view.Calls != calls {
			t.Fatal(string(raw))
		}
		return view.Findings
	}
	a := add("weekly", "Chinese")
	add("unrelated", "other")
	cfg.Manual, cfg.OnChange, cfg.DailyLimit = true, true, 1
	save()
	b := add("weekly", "Use Chinese")
	// Switching on AI must not upgrade a queued local-only check.
	cfg.AIEnabled = true
	save()
	claim(0)
	if got := overview(1, 0)[0]; got.Hi != b || got.Lo != a || got.Local != "conflict" || got.Checked {
		t.Fatal(got)
	}
	_, err = s.QueueAudit(ctx, p, a)
	check(err)
	batch := claim(1)
	if pair := batch.Pairs[0]; !pair.StructuredConflict || pair.Hi.ID != b || pair.Lo.ID != a {
		t.Fatal(pair)
	}
	check(s.CompleteAudit(ctx, batch, []AuditResult{{Hi: b, Lo: a, Kind: "duplicate", Confidence: 90}}))
	if got := overview(1, 1)[0]; got.Local != "conflict" || !got.Checked || got.Kind != "duplicate" {
		t.Fatal(got)
	}
	check(s.DismissAudit(ctx, p, b, a))
	// Even with the AI budget exhausted, local checks report every match.
	c := add("weekly", "Use Chinese")
	claim(0)
	rows := overview(2, 1)
	if rows[0].Hi != c || rows[0].Local != "duplicate" || rows[1].Local != "conflict" {
		t.Fatal(rows)
	}
	check(s.DismissAudit(ctx, p, c, b))
	cfg.DailyLimit = 2
	save()
	batch = claim(1)
	if batch.Pairs[0].Lo.ID != a {
		t.Fatal("wrong conflict pair")
	}
	cfg.AIEnabled = false
	save()
	if err = s.CompleteAudit(ctx, batch, []AuditResult{{Hi: c, Lo: a, Kind: "duplicate"}}); !errors.Is(err, ErrAegissStale) {
		t.Fatal("accepted cancelled review", err)
	}
	claim(0)
	if got := overview(1, 2)[0]; got.Checked {
		t.Fatal(got)
	}
	_, err = s.QueueAudit(ctx, p, 0)
	check(err)
	claim(0)
	overview(1, 2)
	check(s.CloseKnowledge(ctx, p, c, false))
	overview(0, 2)
	var n int
	check(pool.QueryRowContext(ctx, "SELECT count(*) FROM knowledge_live WHERE project_id=$1 AND status='conflict'", p).Scan(&n))
	if n != 2 {
		t.Fatal("dismissal changed recall")
	}
}
