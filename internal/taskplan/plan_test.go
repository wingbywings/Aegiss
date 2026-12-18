package taskplan

import (
	"context"
	"testing"
)

func TestPlanResolvesArtifactDependencyAndRejectsCycle(t *testing.T) {
	def := Definition{Inputs: []string{"1"}, Outputs: []string{"result.txt"}}
	steps := []Step{
		{Key: "first", Operation: "copy", Inputs: []string{"input:1"}, Outputs: []string{"draft.txt"}},
		{Key: "second", Operation: "copy", Inputs: []string{"artifact:draft.txt"}, Outputs: []string{"result.txt"}},
	}
	plan, err := Validate(def, steps)
	if err != nil || len(plan[1].After) != 1 || plan[1].After[0] != "first" {
		t.Fatalf("artifact dependency: %+v, %v", plan, err)
	}
	steps[0].After = []string{"second"}
	if _, err := Validate(def, steps); err == nil {
		t.Fatal("plan with cyclic dependencies accepted")
	}
}

func TestMergeCSVPreservesKeysAndConflictingSourceRows(t *testing.T) {
	step := Step{
		Operation: "merge_csv", Column: "order_id", Inputs: []string{"input:1", "input:2"},
		Outputs: []string{"merged.csv", "conflicts.csv"},
	}
	inputs := [][]byte{
		[]byte("order_id,amount\n001,10\n002,20\n003,30\n"),
		[]byte("order_id,amount\n002,20\n003,32\n004,40\n"),
	}
	result, err := Execute(context.Background(), step, inputs)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"order_id,amount\n001,10\n002,20\n004,40\n", "order_id,amount,_source\n003,30,1\n003,32,2\n"}
	for i, content := range result {
		if string(content) != want[i] {
			t.Errorf("result %d = %q", i, content)
		}
	}
	inputs[1] = []byte("order_id,amount\n")
	if _, err := Execute(context.Background(), step, inputs); err == nil {
		t.Fatal("header-only input passed")
	}
}

func TestPlanPinsAndRechecksFileCapability(t *testing.T) {
	definition := Definition{Inputs: []string{"1"}, Outputs: []string{"out.txt"}}
	original := Step{Key: "copy", Operation: "copy", Inputs: []string{"input:1"}, Outputs: []string{"out.txt"}}
	steps, err := Validate(definition, []Step{original})
	if err != nil || len(steps) != 1 || steps[0].Capability == nil || steps[0].Capability.Version != "1" || len(steps[0].Capability.Digest) != 64 {
		t.Fatalf("plan capability not pinned: %+v %v", steps, err)
	}
	pinned := steps[0]
	if out, err := Execute(t.Context(), pinned, [][]byte{[]byte("copied")}); err != nil || len(out) != 1 || string(out[0]) != "copied" {
		t.Fatal(out, err)
	}
	pinned.Capability.Digest = "stale schema"
	if _, err := Validate(definition, []Step{pinned}); err == nil {
		t.Fatal("planner accepted a changed capability contract")
	}
	if _, err := Execute(context.Background(), pinned, [][]byte{[]byte("copied")}); err == nil {
		t.Fatal("in-process runner accepted a changed capability contract")
	}
}
