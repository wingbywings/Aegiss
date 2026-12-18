package execution

import (
	"github.com/wingbywings/Aegiss/internal/taskplan"
	"testing"
)

func TestFencedDecision(t *testing.T) {
	for _, raw := range []string{"{\"steps\":[]}", "[]", "Looking at the task\n```json\r\n{\"steps\":[]}\n```"} {
		if _, err := decodeDecision(raw); err != nil {
			t.Error(err)
		}
	}
	for _, raw := range []string{"```json\n[]\n```\n```json\n[]\n```", "```json\n[]\n```tail", "{}[]", `{"wait":"no","steps":[{}]}`, `{"steps":[],"Steps":[]}`, `{"steps":[{"unknown":true}]}`, `{"steps":[{"key":"s","key":"t"}]}`, `{"more":true,"read":["input:1"]}`, "null", "[] trailing"} {
		if _, err := decodeDecision(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
func TestConflictingAssignments(t *testing.T) {
	d := decision{Steps: []taskplan.Step{{Outputs: []string{"a.md"}}}, Workers: []taskplan.Subgoal{{Key: "w", Goal: "extract", Outputs: []string{"a.md"}}}}
	if checkAssignment(taskplan.Definition{}, d, nil) != "duplicate_output_owner" {
		t.Fatal("duplicate")
	}
	d.Workers[0].Inputs = []string{"1"}
	if checkAssignment(taskplan.Definition{}, d, nil) != "invalid_worker_scope" {
		t.Fatal("missing input")
	}
	d.Workers[0].Outputs = []string{"b.md"}
	if checkAssignment(taskplan.Definition{Inputs: []string{"1"}}, d, nil) != "" {
		t.Fatal("valid assignment")
	}
}
