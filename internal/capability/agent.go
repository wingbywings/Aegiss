package capability

import "slices"

var agentKinds = []string{"main", "planner", "subplanner", "worker"}

// Default bindings also define role limits, except for shared context tools.
var agentToolGroups = []struct {
	kinds []string
	names []string
}{
	{agentKinds, []string{"read_files", "read_session"}},
	{[]string{"planner"}, []string{"recall_memory", "read_evidence", "search_project"}},
	{[]string{"planner", "worker"}, []string{"request_input"}},
	{[]string{"planner", "subplanner"}, []string{"add_intent"}},
	{[]string{"planner"}, []string{"kill_work", "steer_work", "get_worker_output", "wait_work", "execute_plan", "prove_goal", "review_evidence"}},
	{[]string{"worker"}, []string{"extract_source", "compare_sources", "read_public", "playwright_cli", "use_skill"}},
	{[]string{"worker"}, fileProposalTools()},
}

func fileProposalTools() []string {
	names := []string{"submit_steps"}
	for _, file := range Files() {
		names = append(names, file.Name)
	}
	return names
}

func AllAgentTools() []string {
	var names []string
	for _, group := range agentToolGroups {
		names = append(names, group.names...)
	}
	return names
}

// AgentTools returns the default selection for a role with no override.
func AgentTools(kind string) []string {
	var names []string
	for _, group := range agentToolGroups {
		if slices.Contains(group.kinds, kind) {
			names = append(names, group.names...)
		}
	}
	return names
}

func AgentCatalog() map[string][]string {
	catalog := map[string][]string{}
	for _, kind := range agentKinds {
		catalog[kind] = AgentTools(kind)
	}
	return catalog
}

func KnownAgentTool(name string) bool {
	for _, group := range agentToolGroups {
		if slices.Contains(group.names, name) {
			return true
		}
	}
	return false
}

func KnownAgentKind(kind string) bool {
	return slices.Contains(agentKinds, kind)
}

// Role overrides can share read-only context but cannot grant execution
// to a planner or plan approval to a worker. Also applies to saved snapshots.
func AgentToolAllowed(kind, name string) bool {
	if !KnownAgentKind(kind) {
		return false
	}
	switch name {
	case "recall_memory", "read_evidence", "read_session", "read_files", "request_input":
		return true
	}
	for _, group := range agentToolGroups {
		if slices.Contains(group.names, name) {
			return slices.Contains(group.kinds, kind)
		}
	}
	return false
}

func AllowedAgentTools() map[string][]string {
	out := map[string][]string{}
	for _, kind := range agentKinds {
		for _, name := range AllAgentTools() {
			if AgentToolAllowed(kind, name) {
				out[kind] = append(out[kind], name)
			}
		}
	}
	return out
}

func ValidAgentTools(kind string, tools []string) bool {
	if !KnownAgentKind(kind) {
		return false
	}
	for i, name := range tools {
		if !AgentToolAllowed(kind, name) || slices.Contains(tools[:i], name) {
			return false
		}
	}
	return true
}
