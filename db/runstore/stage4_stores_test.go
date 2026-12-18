package runstore

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/sidequestion"
)

func TestStage3AndStage4StoresAndApprovalSuspension(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetInitialPassword(ctx, []byte("test-hash")); err != nil {
		t.Fatal(err)
	}
	proj, err := store.CreateProject(ctx, "s34-proj", fmtUniqueKey("s34"))
	if err != nil {
		t.Fatal(err)
	}

	// Stage 3: Exploration + Node + Activity + Conversation + SideQuestion
	exp, err := store.CreateExploration(ctx, proj.ID, nil, "desc", "goal", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	es := store.ExplorationGraph(exp.ID)
	intentID, err := es.AddNode(ctx, NodeKindIntent, map[string]any{"summary": "step 1"}, 5, StateIntentOpen, "planner")
	if err != nil || intentID <= 0 {
		t.Fatalf("AddNode failed: %d %v", intentID, err)
	}
	claimed, err := es.ClaimNextIntent(ctx, "work#1")
	if err != nil || claimed == nil || claimed.ID != intentID {
		t.Fatalf("ClaimNextIntent failed: %+v %v", claimed, err)
	}
	if err := es.AppendActivity(ctx, &Activity{Worker: "work#1", Kind: "text", Summary: "done"}); err != nil {
		t.Fatal(err)
	}

	conv, err := store.CreateConversation(ctx, &proj.ID, "assistant", "Test Chat", nil)
	if err != nil {
		t.Fatal(err)
	}
	p := sidequestion.Parent{ConversationID: conv.ID}
	snap := sidequestion.Snapshot{Parent: p, RunID: 1, Version: 1, CapturedAt: time.Now().UTC()}
	if err := store.SaveSideSnapshot(ctx, snap); err != nil {
		t.Fatal(err)
	}
	sq, existed, err := store.StartSideRequest(ctx, p, snap, "cid-1", "status?")
	if err != nil || existed || sq == nil {
		t.Fatalf("StartSideRequest failed: existed=%v err=%v", existed, err)
	}

	// Stage 4: Approval rules + request + decision
	ruleID, err := store.SaveApprovalRule(ctx, &ApprovalRule{
		Name:        "Ask before rm",
		ToolPattern: "Bash",
		ArgPattern:  `\brm\b`,
		Action:      "ask",
		Enabled:     true,
		Priority:    10,
	})
	if err != nil || ruleID <= 0 {
		t.Fatalf("SaveApprovalRule failed: %v", err)
	}
	req, err := store.CreateApprovalRequest(ctx, &ApprovalRequest{
		ProjectID:     &proj.ID,
		ExplorationID: &exp.ID,
		Tool:          "Bash",
		Input:         json.RawMessage(`{"command":"rm file"}`),
		RuleID:        &ruleID,
		Reason:        "Ask before rm",
		Status:        "pending",
	})
	if err != nil {
		t.Fatal(err)
	}
	decided, err := store.DecideApprovalRequest(ctx, req.ID, "approved", "lgtm")
	if err != nil || decided.Status != "approved" {
		t.Fatalf("DecideApprovalRequest failed: %+v %v", decided, err)
	}
}
