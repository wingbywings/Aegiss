package runstore

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func TestGroundedKnowledgeFeedback(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	enableTestRecall(t, ctx, s, p)
	f := KnowledgeForm{Subject: "Product", Kind: "product", Predicate: "counting method", Category: "convention", Body: "Count stable releases", Evidence: "reviewed", Aliases: []string{"product.example"}, DistinctNames: []string{"Product Cloud"}, Scope: KnowledgeScope{Operations: []string{"count"}}}
	memory, err := s.VerifyKnowledge(ctx, p, 0, f)
	requireP0(t, err)
	unseen, err := s.VerifyKnowledge(ctx, p, 0, KnowledgeForm{Subject: "Other", Predicate: "price", Body: "Consult pricing", Evidence: "reviewed"})
	requireP0(t, err)
	_, _, task, err := s.CreateResearch(ctx, ResearchStart{ProjectID: p, Title: "Product weekly", Goal: "Product release count", Scope: m2Scope(1)})
	requireP0(t, err)
	g := s.ExplorationGraph(task.ID)
	_, claim := p0Claim(t, ctx, g)
	call := WithExecution(ctx, claim.Revision, claim.AttemptID)
	raw, err := s.Knowledge(call, p, KnowledgeQuery{}, &KnowledgeReader{Task: task.ID, Role: "worker", Context: "Product count", Focus: "Product count", Auto: true})
	requireP0(t, err)
	if !strings.Contains(string(raw), "Count stable releases") {
		t.Fatal(string(raw))
	}
	rid, err := g.BeginReceipt(call, claim.ID, "WebFetch")
	requireP0(t, err)
	u, _ := url.Parse("https://example.org/p1")
	status := 200
	result := toolreceipt.Result{Target: toolreceipt.URLTarget(u), RequestTarget: toolreceipt.URLTarget(u), HTTPStatus: &status}
	result.Data([]byte("release log"))
	requireP0(t, g.FinishReceipt(call, rid, "ok", result))
	fact, err := g.RecordWorkerFact(call, claim.ID, claim.Owner, map[string]any{"summary": "Product release list", "confidence": "observed", "evidence": "Official release log includes preview separately", "receipt_ids": []int64{rid}})
	requireP0(t, err)
	in := KnowledgeFeedbackInput{ProjectID: p, VersionID: memory, ExplorationID: task.ID, Operator: "worker", FactID: fact, Conclusion: "Count stable releases separately"}
	for _, bad := range []KnowledgeFeedbackInput{func() KnowledgeFeedbackInput { x := in; x.VersionID = unseen; return x }(), func() KnowledgeFeedbackInput { x := in; x.FactID = 0; return x }(), func() KnowledgeFeedbackInput { x := in; x.Operator = "planner"; return x }()} {
		if _, err = s.AgentKnowledgeFeedback(call, bad); err == nil {
			t.Fatal("accepted bad attribution", bad)
		}
	}
	if _, err = s.AgentKnowledgeFeedback(WithExecution(ctx, claim.Revision+1, claim.AttemptID), in); err == nil {
		t.Fatal("accepted wrong revision")
	}
	cited, err := s.AgentKnowledgeFeedback(call, in)
	requireP0(t, err)
	again, err := s.AgentKnowledgeFeedback(call, in)
	requireP0(t, err)
	if cited.ID != again.ID || cited.RecallUseID == nil || cited.Revision == nil || *cited.Revision != claim.Revision {
		t.Fatal(cited, again)
	}
	in.Kind = "correction"
	in.Correction = "Count stable releases and explicitly list previews separately"
	in.Reason = "Official log supplies separate preview releases"
	correction, err := s.AgentKnowledgeFeedback(call, in)
	requireP0(t, err)
	if correction.CandidateID == nil {
		t.Fatal(correction)
	}
	quality := func() map[string]any {
		t.Helper()
		b, err := s.KnowledgeQuality(ctx, p, task.ID)
		requireP0(t, err)
		var out map[string]any
		requireP0(t, json.Unmarshal(b, &out))
		return out
	}
	if q := quality(); q["cited_versions"] != float64(0) {
		t.Fatal("provisional citation counted", q)
	}
	requireP0(t, g.SetIntentState(call, claim.ID, []string{"running"}, "done", "ok"))
	if q := quality(); q["cited_versions"] != float64(1) || q["corrections"] != float64(1) || q["pending_corrections"] != float64(1) || q["linked_versions"] != float64(0) {
		t.Fatal(q)
	}
	v := m2Snapshot(1, 1, []int64{rid}, func(snap *ResearchSnapshot) { snap.Products[0].Metrics[0].Evidence.FactIDs = []int64{fact} })
	raw, _ = json.Marshal(v)
	version, val, err := s.SubmitResearch(ctx, p, task.ID, raw)
	requireP0(t, err)
	if !val.OK || version.Status != "validated" {
		t.Fatal(version, val)
	}
	if q := quality(); q["linked_versions"] != float64(1) {
		t.Fatal(q)
	}
	draft, err := s.ExtractionDraft(ctx, p, *correction.CandidateID)
	requireP0(t, err)
	if draft.SourceTask != task.ID || len(draft.Aliases) != 1 || len(draft.DistinctNames) != 1 || draft.Body != in.Correction {
		t.Fatal(draft)
	}
	// Rejection keeps the original live and permits a fresh suggestion.
	requireP0(t, s.CloseKnowledge(ctx, p, *correction.CandidateID, true))
	corrected, err := s.RecordKnowledgeFeedback(ctx, KnowledgeFeedbackInput{ProjectID: p, VersionID: memory, Kind: "correction", Correction: in.Correction, Reason: "Owner reviewed the new official log", ExplorationID: task.ID, FactID: fact, Operator: "operator"})
	requireP0(t, err)
	if corrected.RecallUseID == nil || corrected.CandidateID == nil || *corrected.CandidateID == *correction.CandidateID {
		t.Fatal("reused rejected correction", corrected)
	}
	newDraft, err := s.ExtractionDraft(ctx, p, *corrected.CandidateID)
	requireP0(t, err)
	verified, err := s.VerifyKnowledge(ctx, p, *corrected.CandidateID, *newDraft)
	requireP0(t, err)
	var state string
	requireP0(t, s.pool.QueryRowContext(ctx, "SELECT state FROM knowledge_versions WHERE id=$1", memory).Scan(&state))
	if state != "superseded" {
		t.Fatal("original remained active", state)
	}
	requireP0(t, s.pool.QueryRowContext(ctx, "SELECT status FROM knowledge_live WHERE id=$1", verified).Scan(&state))
	if state != "active" {
		t.Fatal("correction unavailable", state)
	}
	newGoal := "Review the product counting method"
	_, err = s.ReviseExploration(ctx, task.ID, ExplorationEdit{Goal: &newGoal, Expected: claim.Revision})
	requireP0(t, err)
	if q := quality(); q["cited_versions"] != float64(0) || q["linked_versions"] != float64(0) {
		t.Fatal("historical use was counted in the new revision", q)
	}
	raw, err = s.KnowledgeQualityAtRevision(ctx, p, task.ID, claim.Revision)
	requireP0(t, err)
	var historical map[string]any
	requireP0(t, json.Unmarshal(raw, &historical))
	if historical["cited_versions"] != float64(1) || historical["linked_versions"] != float64(1) || historical["research_version"] != float64(version.ID) {
		t.Fatal("historical evidence was lost", historical)
	}
}
