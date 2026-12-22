package runstore

import (
	"encoding/json"
	"errors"
	"testing"
)

func proofNode(id int64, kind, state string, payload any) *ExplorationNode {
	raw, _ := json.Marshal(payload)
	return &ExplorationNode{
		ID:        id,
		Kind:      kind,
		State:     state,
		Payload:   raw,
		Revision:  1,
		AttemptID: id,
	}
}

func proofFact(id, intentID, attemptID int64, reviewOf int64, result string) *ExplorationNode {
	raw, _ := json.Marshal(map[string]any{
		"evidence":      "ok",
		"confidence":    "observed",
		"review_of":     reviewOf,
		"review_result": result,
	})
	return &ExplorationNode{
		ID:        id,
		Kind:      NodeKindFact,
		State:     StateFactConfirmed,
		Payload:   raw,
		Revision:  1,
		AttemptID: attemptID,
	}
}

func TestCheckProofReview(t *testing.T) {
	goal := proofNode(848, NodeKindGoal, StateGoalOpen, map[string]any{"summary": "root"})
	workIntent := proofNode(895, NodeKindIntent, StateIntentDone, map[string]any{})
	anchorFact := proofFact(896, workIntent.ID, workIntent.AttemptID, 0, "")

	oldReview := proofNode(889, NodeKindIntent, StateIntentDone, map[string]any{
		"review_of":      anchorFact.ID,
		"review_goal_id": goal.ID,
	})
	oldReviewFact := proofFact(894, oldReview.ID, oldReview.AttemptID, anchorFact.ID, "passed")

	latestReview := proofNode(897, NodeKindIntent, StateIntentDone, map[string]any{
		"review_of":      anchorFact.ID,
		"review_goal_id": goal.ID,
	})
	r1 := proofFact(898, latestReview.ID, latestReview.AttemptID, anchorFact.ID, "passed")
	r2 := proofFact(899, latestReview.ID, latestReview.AttemptID, anchorFact.ID, "passed")
	r3 := proofFact(900, latestReview.ID, latestReview.AttemptID, anchorFact.ID, "passed")
	r4 := proofFact(901, latestReview.ID, latestReview.AttemptID, anchorFact.ID, "")
	r5 := proofFact(902, latestReview.ID, latestReview.AttemptID, anchorFact.ID, "passed")

	nodes := []*ExplorationNode{goal, workIntent, anchorFact, oldReview, oldReviewFact, latestReview, r1, r2, r3, r4, r5}
	edges := []ExplorationEdge{
		{SrcID: workIntent.ID, Rel: RelYields, DstID: anchorFact.ID},
		{SrcID: oldReview.ID, Rel: RelYields, DstID: oldReviewFact.ID},
		{SrcID: latestReview.ID, Rel: RelYields, DstID: r1.ID},
		{SrcID: latestReview.ID, Rel: RelYields, DstID: r2.ID},
		{SrcID: latestReview.ID, Rel: RelYields, DstID: r3.ID},
		{SrcID: latestReview.ID, Rel: RelYields, DstID: r4.ID},
		{SrcID: latestReview.ID, Rel: RelYields, DstID: r5.ID},
	}
	g := IndexEvidence(nodes, edges)

	t.Run("all facts from latest passing review pass", func(t *testing.T) {
		if err := g.CheckProof(goal.ID, []int64{anchorFact.ID, r1.ID, r2.ID, r3.ID, r4.ID, r5.ID}); err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
	})

	t.Run("original and latest verdict only pass", func(t *testing.T) {
		if err := g.CheckProof(goal.ID, []int64{anchorFact.ID, r5.ID}); err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
	})

	t.Run("missing final verdict returns review_missing", func(t *testing.T) {
		err := g.CheckProof(goal.ID, []int64{anchorFact.ID, r1.ID, r2.ID})
		var gap *ProofGap
		if !errors.As(err, &gap) || gap.Code != "review_missing" {
			t.Fatalf("expected review_missing, got %v", err)
		}
	})

	t.Run("citing old review returns review_stale", func(t *testing.T) {
		err := g.CheckProof(goal.ID, []int64{anchorFact.ID, oldReviewFact.ID, r5.ID})
		var gap *ProofGap
		if !errors.As(err, &gap) || gap.Code != "review_stale" {
			t.Fatalf("expected review_stale, got %v", err)
		}
	})

	t.Run("passed fact before failed verdict returns review_stale", func(t *testing.T) {
		failedVerdict := proofFact(903, latestReview.ID, latestReview.AttemptID, anchorFact.ID, "failed")
		gFail := IndexEvidence(
			append(nodes, failedVerdict),
			append(edges, ExplorationEdge{SrcID: latestReview.ID, Rel: RelYields, DstID: failedVerdict.ID}),
		)
		err := gFail.CheckProof(goal.ID, []int64{anchorFact.ID, r1.ID, r5.ID})
		var gap *ProofGap
		if !errors.As(err, &gap) || gap.Code != "review_stale" {
			t.Fatalf("expected review_stale, got %v", err)
		}
	})
}
