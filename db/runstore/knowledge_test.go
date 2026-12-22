package runstore

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func enableTestRecall(t *testing.T, ctx context.Context, s *AegissStore, project int64) KnowledgeSettings {
	t.Helper()
	settings, err := s.KnowledgeSettings(ctx, project)
	if err != nil || settings.Recall || settings.Extract {
		t.Fatalf("new domain memory settings: %+v, err=%v", settings, err)
	}
	settings.Recall = true
	settings, err = s.SaveKnowledgeSettings(ctx, project, settings)
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

func TestKnowledgeLifecycle(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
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
	a, err := s.CreateProject(ctx, "A", "ka")
	check(err)
	b, err := s.CreateProject(ctx, "B", "kb")
	check(err)
	first, err := s.CreateExploration(ctx, a.ID, nil, "", "Atlas 报表", 1, 0)
	check(err)
	second, err := s.CreateExploration(ctx, b.ID, nil, "", "Atlas 报表", 1, 0)
	check(err)
	f := KnowledgeForm{Kind: "service", Subject: "Atlas", Predicate: "格式", Object: "CSV", Body: "使用 UTF8 CSV", Evidence: "已确认", Category: "convention", Applies: "报表"}
	id, err := s.VerifyKnowledge(ctx, a.ID, 0, f)
	check(err)
	other := f
	other.Body = "secret-B"
	_, err = s.VerifyKnowledge(ctx, b.ID, 0, other)
	check(err)
	q := KnowledgeQuery{}
	reader := &KnowledgeReader{Task: first.ID, Role: "worker", Auto: true}
	get := func(q KnowledgeQuery, r *KnowledgeReader) string {
		t.Helper()
		res, e := s.Knowledge(ctx, a.ID, q, r)
		check(e)
		return string(res)
	}
	if result := get(q, reader); result != "[]" {
		t.Fatal("new domain recalled knowledge before opt-in", result)
	}
	settings := enableTestRecall(t, ctx, s, a.ID)
	enableTestRecall(t, ctx, s, b.ID)
	// Retrying the original request must not reset the saved switch.
	_, err = s.CreateProject(ctx, "A", "ka")
	check(err)
	if result := get(q, reader); !strings.Contains(result, f.Body) || strings.Contains(result, other.Body) {
		t.Fatal(result)
	}
	for _, mode := range []string{"text", "vector", "graph", "summary"} {
		if result := get(KnowledgeQuery{Mode: mode, Query: "Atlas 格式 CSV 使用 UTF8 CSV"}, nil); mode == "vector" && !strings.Contains(result, f.Body) {
			t.Fatal("no cosine result", result)
		}
	}
	if _, err = s.Knowledge(ctx, b.ID, q, reader); err == nil {
		t.Fatal("forged context")
	}
	other.SourceTask = second.ID
	if _, err = s.VerifyKnowledge(ctx, a.ID, 0, other); !errors.Is(err, ErrKnowledge) {
		t.Fatal("foreign source", err)
	}
	past := time.Now().Add(-time.Hour)
	for _, category := range []string{"exception", "fact"} {
		x := f
		x.Body = "no-leak"
		x.Category = category
		if category == "fact" {
			x.ExpiresAt = &past
		}
		_, err = s.VerifyKnowledge(ctx, a.ID, 0, x)
		check(err)
	}
	if result := get(q, reader); strings.Contains(result, "no-leak") || !strings.Contains(result, f.Body) {
		t.Fatal(result)
	}
	chat, err := s.CreateConversation(ctx, &a.ID, "assistant", "chat", nil)
	check(err)
	r := &KnowledgeReader{Conversation: chat.ID, Role: "assistant", Context: "Atlas", Auto: true}
	if get(q, r) != "[]" {
		t.Fatal("condition bypass")
	}
	r.Context = "其他报表"
	if get(q, r) != "[]" {
		t.Fatal("irrelevant subject")
	}
	r.Context = "Atlas 报表"
	if get(q, r) == "[]" {
		t.Fatal("relevant chat missed")
	}
	clash := f
	clash.Body = "use JSON"
	cid, err := s.VerifyKnowledge(ctx, a.ID, 0, clash)
	check(err)
	if get(q, reader) != "[]" || !strings.Contains(get(KnowledgeQuery{Status: "conflict"}, nil), clash.Body) {
		t.Fatal("conflict visibility")
	}
	check(s.CloseKnowledge(ctx, a.ID, cid, false))
	if get(q, reader) == "[]" {
		t.Fatal("conflict resolution")
	}
	f.Body = "corrected UTF8"
	newer, err := s.VerifyKnowledge(ctx, a.ID, id, f)
	check(err)
	if _, err = s.VerifyKnowledge(ctx, a.ID, id, f); !errors.Is(err, ErrAegissStale) {
		t.Fatal("stale update accepted", err)
	}
	if value := get(q, reader); !strings.Contains(value, f.Body) || strings.Contains(value, "使用 UTF8") {
		t.Fatal(value)
	}
	check(s.CloseKnowledge(ctx, a.ID, newer, false))
	for _, mode := range []string{"text", "vector", "graph", "summary", ""} {
		if result := get(KnowledgeQuery{Query: "Atlas", Mode: mode}, nil); result != "[]" {
			t.Fatal(mode, result)
		}
	}
	if get(q, reader) != "[]" {
		t.Fatal("withdrawal")
	}
	uses, err := s.KnowledgeUses(ctx, a.ID, id, 0)
	check(err)
	if !strings.Contains(string(uses), "assistant") || !strings.Contains(string(uses), "worker") {
		t.Fatal(string(uses))
	}
	artifact, err := s.PublishDomainArtifact(ctx, a.ID, DomainArtifact{Name: "saved", Task: &first.ID, Path: "data"}, []byte("a"))
	check(err)
	f.Artifact = artifact.ID
	_, err = s.VerifyKnowledge(ctx, a.ID, 0, f)
	check(err)
	if get(q, reader) == "[]" {
		t.Fatal("missing artifact-backed knowledge")
	}
	check(s.WithdrawDomainArtifact(ctx, a.ID, artifact.ID))
	if get(q, reader) != "[]" {
		t.Fatal("withdrawn evidence still active")
	}

	settings.Extract = true
	settings, err = s.SaveKnowledgeSettings(ctx, a.ID, settings)
	check(err)
	if _, err = s.SaveKnowledgeSettings(ctx, a.ID, KnowledgeSettings{}); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	if err = s.QueueExtraction(ctx, a.ID, first.ID); !errors.Is(err, ErrKnowledge) {
		t.Fatal("unfinished task accepted")
	}
	graph := s.ExplorationGraph(first.ID)
	for _, confidence := range []string{"observed", "inferred", "observed"} {
		_, err = graph.AddNode(ctx, "fact", map[string]any{"summary": "checked-example", "confidence": confidence, "evidence": "log checked"}, 0, "confirmed", "worker")
		check(err)
	}
	_, err = graph.AddNode(ctx, "fact", map[string]any{"summary": "unverified"}, 0, "confirmed", "worker")
	check(err)
	check(s.SetExplorationStatus(ctx, first.ID, "failed", "private summary"))
	job, err := s.ClaimExtraction(ctx, time.Minute)
	check(err)
	if job == nil || job.Task != first.ID {
		t.Fatal(job)
	}
	in, err := s.ExtractionInput(ctx, job, nil)
	check(err)
	if len(in.Materials) != 3 {
		t.Fatal(in)
	}
	drafts := []ExtractionProposal{}
	for _, predicate := range []string{"failure mode", "precondition"} {
		drafts = append(drafts, ExtractionProposal{Form: KnowledgeForm{Subject: "Atlas", Predicate: predicate, Category: "warning", Body: "Check " + predicate, Evidence: "log checked"}, Keys: []string{"E1", "E3"}})
	}
	check(s.CompleteExtraction(ctx, job, in, drafts, nil))

	var pending []struct {
		ID       int64
		Category string
	}
	check(json.Unmarshal([]byte(get(KnowledgeQuery{Status: "pending"}, nil)), &pending))
	if len(pending) != 2 || pending[0].Category != "warning" || get(q, reader) != "[]" {
		t.Fatal(pending)
	}
	check(s.CloseKnowledge(ctx, a.ID, pending[0].ID, true))
	f.Artifact = 0
	f.Category = "warning"
	_, err = s.VerifyKnowledge(ctx, a.ID, pending[1].ID, f)
	check(err)
	if !strings.Contains(get(q, reader), "source_task") {
		t.Fatal("no trace")
	}
	settings.Recall = false
	settings, err = s.SaveKnowledgeSettings(ctx, a.ID, settings)
	check(err)
	if get(q, reader) != "[]" {
		t.Fatal("disabled recall")
	}
	finish := func(goal string) {
		t.Helper()
		task, err := s.CreateExploration(ctx, a.ID, nil, "", goal, 1, 0)
		check(err)
		_, err = s.ExplorationGraph(task.ID).AddNode(ctx, "fact", map[string]any{"summary": goal, "evidence": "log"}, 0, "confirmed", "worker")
		check(err)
		check(s.SetExplorationStatus(ctx, task.ID, "failed", ""))
	}
	finish("paused-task")
	if rows := get(KnowledgeQuery{Status: "pending"}, nil); rows != "[]" {
		t.Fatal("extracted with recall off", rows)
	}
	settings.Recall = true
	_, err = s.SaveKnowledgeSettings(ctx, a.ID, settings)
	check(err)
	finish("resumed-task")
	resumed, err := s.ClaimExtraction(ctx, time.Minute)
	check(err)
	if resumed == nil {
		t.Fatal("missing extraction after resume")
	}
	materials, err := s.ExtractionInput(ctx, resumed, nil)
	check(err)
	if len(materials.Materials) != 1 || !strings.Contains(materials.Materials[0].Text, "resumed-task") {
		t.Fatal(materials)
	}
}

func TestKnowledgeReviewRaceAndRankedPages(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	domain, err := s.CreateProject(ctx, "Memory", "recall-domain")
	if err != nil {
		t.Fatal(err)
	}
	p := domain.ID
	enableTestRecall(t, ctx, s, p)
	f := KnowledgeForm{Subject: "API", Predicate: "quota", Body: "rate limit", Applies: "prod", Evidence: "owner"}
	id, err := s.VerifyKnowledge(ctx, p, 0, f)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.CreateConversation(ctx, &p, "assistant", "chat", nil)
	if err != nil {
		t.Fatal(err)
	}
	recall := func(scope string) string {
		t.Helper()
		raw, err := s.Knowledge(ctx, p, KnowledgeQuery{}, &KnowledgeReader{Conversation: c.ID, Role: "assistant", Context: scope, Auto: true})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if recall("API nonprod") != "[]" || recall("GraphAPI prod") != "[]" || recall("API PROD") == "[]" {
		t.Fatal("inexact scope")
	}
	different := f
	different.Applies = "staging"
	different.Body = "alternate rate"
	if _, err = s.VerifyKnowledge(ctx, p, 0, different); err != nil {
		t.Fatal(err)
	}
	if recall("API prod staging") != "[]" || recall("API staging") == "[]" {
		t.Fatal("overlapping conditions")
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := s.VerifyKnowledge(ctx, p, id, f); results <- err }()
	}
	var ok, stale int
	for range 2 {
		switch err := <-results; {
		case err == nil:
			ok++
		case errors.Is(err, ErrAegissStale):
			stale++
		default:
			t.Fatal(err)
		}
	}
	if ok != 1 || stale != 1 {
		t.Fatalf("ok=%d stale=%d", ok, stale)
	}
	for i := range 45 {
		f.Subject = "Subject " + strconv.Itoa(i)
		f.Body = "pagination " + strings.Repeat("suffix ", i%5)
		if _, err = s.VerifyKnowledge(ctx, p, 0, f); err != nil {
			t.Fatal(err)
		}
	}
	found := map[int64]bool{}
	q := KnowledgeQuery{Query: "pagination", Mode: "text"}
	for range 2 {
		raw, err := s.Knowledge(ctx, p, q, nil)
		if err != nil {
			t.Fatal(err)
		}
		var rows []struct{ ID int64 }
		if err = json.Unmarshal(raw, &rows); err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if found[r.ID] {
				t.Fatal("repeated result", r.ID)
			}
			found[r.ID] = true
			q.Before = r.ID
		}
	}
	if len(found) != 45 {
		t.Fatal("missing results", len(found))
	}
}
