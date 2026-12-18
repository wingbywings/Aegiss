package capability

import (
	"slices"
	"testing"
)

func TestAgentToolSelections(t *testing.T) {
	all := AllAgentTools()
	for kind, defaults := range AgentCatalog() {
		if !ValidAgentTools(kind, nil) || !ValidAgentTools(kind, []string{}) ||
			!ValidAgentTools(kind, defaults) || ValidAgentTools(kind, all) || !ValidAgentTools(kind, AllowedAgentTools()[kind]) {
			t.Fatalf("%s does not enforce its allowed tools", kind)
		}
		if ValidAgentTools(kind, []string{"missing"}) || ValidAgentTools(kind, []string{"copy", "copy"}) {
			t.Fatalf("%s accepted an invalid selection", kind)
		}
		for _, name := range []string{"read_files", "read_session"} {
			if !slices.Contains(defaults, name) {
				t.Fatalf("%s missing discussion tool %s", kind, name)
			}
		}
		for _, name := range []string{"execute_plan", "prove_goal", "review_evidence", "steer_work", "kill_work", "recall_memory"} {
			if slices.Contains(defaults, name) != (kind == "planner") {
				t.Fatalf("unexpected default %s for %s", name, kind)
			}
		}
		if slices.Contains(defaults, "extract_source") != (kind == "worker") ||
			slices.Contains(defaults, "add_intent") != (kind == "planner" || kind == "subplanner") {
			t.Fatalf("incorrect delegation defaults for %s", kind)
		}
		for _, file := range Files() {
			if slices.Contains(defaults, file.Name) != (kind == "worker") {
				t.Fatalf("incorrect file default %s for %s", file.Name, kind)
			}
		}
	}
	if ValidAgentTools("unknown", nil) || len(AgentTools("main")) != 2 {
		t.Fatal("invalid role or main defaults")
	}
}
