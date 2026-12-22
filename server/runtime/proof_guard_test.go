package runtimeapi

import (
	"encoding/json"
	"fmt"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
)

func TestProofGuardPlannerToolCalls(t *testing.T) {
	t.Setenv("AEGISS_PROOF_STALL_LIMIT", "3")
	ctx, s := openRuntimeTestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetInitialPassword(ctx, []byte("fixture")))
	project, err := s.CreateProject(ctx, "proof", "proof")
	must(err)
	exp, err := s.CreateExploration(ctx, project.ID, nil, "", "verify", 2, 0)
	must(err)
	ctx = db.WithExecution(ctx, exp.Revision, 0)
	g := s.ExplorationGraph(exp.ID)
	node := func(kind, state string) int64 {
		id, err := g.AddNode(ctx, kind, map[string]any{"summary": "result", "evidence": "observed"}, 0, state, "fixture")
		must(err)
		return id
	}
	goal := node("goal", "open")
	call := func(tool, input, id string) actool.Result {
		for _, op := range agentrt.NewToolSet(g, "planner").PlannerTools() {
			if op.Name() == tool {
				r, err := op.Call(ctx, json.RawMessage(input), &actool.ToolContext{ToolUseID: id})
				must(err)
				return r
			}
		}
		t.Fatal(tool)
		return actool.Result{}
	}
	prove := func(fact int64, id string) actool.Result {
		return call("prove_goal", fmt.Sprintf(`{"goal_id":%d,"fact_ids":[%d],"summary":"done"}`, goal, fact), id)
	}
	for i := 1; i <= 3; i++ {
		r := prove(node("fact", "confirmed"), fmt.Sprint(i))
		var p db.ProofGap
		must(json.Unmarshal([]byte(r.Flatten()), &p))
		if !r.IsError || p.Failures != i || p.Stalled != (i == 3) {
			t.Fatal(r.Flatten())
		}
	}
	if !call("create_intent", `{"summary":"same"}`, "dup").IsError {
		t.Fatal("duplicate allowed")
	}
	other := node("goal", "open")
	if call("create_intent", fmt.Sprintf(`{"summary":"other","parent_id":%d}`, other), "other").IsError {
		t.Fatal("independent goal blocked")
	}
	f := node("fact", "confirmed")
	must(g.Link(ctx, node("intent", "done"), f, db.RelYields))
	if r := prove(f, "repair"); r.IsError {
		t.Fatal(r.Flatten())
	}
	if b, _, err := g.ProofWait(ctx, goal); err != nil || b {
		t.Fatal("repair did not clear stall", err)
	}
}
