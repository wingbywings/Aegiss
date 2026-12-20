package runtimeapi

import (
	"slices"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func TestSessionToolCatalogByRole(t *testing.T) {
	api := &aegissAPI{}
	var reference []string
	for _, tc := range []struct{ agent, allowed, denied string }{
		{"goals", "set_goals", "Bash"},
		{"mainagent", "revise_and_restart", "prove_goal"},
		{"planner", "steer_worker", "record_fact"},
		{"worker", "record_fact", "create_intent"},
		{"auto", "spawn_task", "prove_goal"},
		{"assistant", "Read", "spawn_task"},
		{"reviewer", "Read", "spawn_task"},
	} {
		catalog := execution.SessionToolCatalog(tc.agent, api.roleToolCatalog())
		var keys []string
		for _, c := range catalog {
			if slices.Contains(keys, c.Key) {
				t.Fatalf("duplicate tool %q", c.Key)
			}
			keys = append(keys, c.Key)
			if c.Key == "get_worker_trace" && !slices.Equal(c.SupportedBy, []string{"mainagent", "planner", "auto"}) {
				t.Fatalf("missing shared tool roles: %+v", c)
			}
			if tc.agent == "goals" && c.Unavailable == "" && c.Key != "set_constraints" && c.Key != "set_goals" {
				t.Errorf("unexpected goal tool %s", c.Key)
			}
		}
		for _, key := range []string{"set_goals", "add_constraint", "prove_goal", "record_fact", "spawn_task", "Read", "WebFetch", "web_search", "domain_knowledge", "Compress", "SearchExtraTools", "ExecuteExtraTool"} {
			if !slices.Contains(keys, key) {
				t.Errorf("%s catalog missing %s", tc.agent, key)
			}
		}
		if reference == nil {
			reference = keys
		} else if !slices.Equal(reference, keys) {
			t.Errorf("inconsistent catalog for %s", tc.agent)
		}
		if validSessionTools(db.SessionTools{"Skill"}, catalog) || validSessionTools(db.SessionTools{"ExecuteExtraTool"}, catalog) || validSessionTools(db.SessionTools{"mcp:1:mcp__docs__read"}, catalog) {
			t.Fatal("automatic tool can be enabled independently")
		}
		if !validSessionTools(db.SessionTools{tc.allowed}, catalog) || validSessionTools(db.SessionTools{tc.denied}, catalog) || validSessionTools(db.SessionTools{tc.allowed, tc.allowed}, catalog) {
			t.Errorf("invalid permissions for %s", tc.agent)
		}
	}
}
