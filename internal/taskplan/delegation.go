package taskplan

import (
	"fmt"
	"slices"
	"strings"
)

const MaxDelegationDepth = 2
const MaxDelegations = 8

type Subgoal struct {
	Key      string    `json:"key"`
	Goal     string    `json:"goal"`
	Role     string    `json:"role,omitempty"`
	Inputs   []string  `json:"input_versions,omitempty"`
	Outputs  []string  `json:"outputs"`
	Steps    []Step    `json:"steps,omitempty"`
	Children []Subgoal `json:"children,omitempty"`
}

// StaticPlan also checks leaf scopes. Execute must never fall through to a model.
func StaticPlan(def Definition) bool {
	if ValidateDelegation(def) != nil {
		return false
	}
	var flatten func([]Subgoal) ([]Step, bool)
	flatten = func(children []Subgoal) ([]Step, bool) {
		var all []Step
		for _, goal := range children {
			steps, ok := flatten(goal.Children)
			if !ok {
				return nil, false
			}
			plan, err := ValidateProposal(goal, append(steps, goal.Steps...))
			if err != nil {
				return nil, false
			}
			all = append(all, plan...)
		}
		return all, true
	}
	children, ok := flatten(def.Delegations)
	_, err := Validate(def, append(children, def.Steps...))
	return ok && err == nil
}

func ValidRoleKey(key string) bool { return identifier.MatchString(key) }

func ValidateDelegation(def Definition) error {
	return validateDelegation(def, true)
}

// ValidateWorkerQueue checks independent leaf goals. The static subplanner
// tree limit does not apply to the number of queued workers.
func ValidateWorkerQueue(def Definition) error {
	for _, goal := range def.Delegations {
		if goal.Role != "" || len(goal.Children)+len(goal.Steps) > 0 {
			return fmt.Errorf("worker %q must be a single leaf goal", goal.Key)
		}
	}
	return validateDelegation(def, false)
}

func validateDelegation(def Definition, static bool) error {
	total := 0
	var verify func([]Subgoal, []string, []string, int) error
	verify = func(items []Subgoal, inputs, outputs []string, depth int) error {
		keys := map[string]bool{}
		for _, item := range items {
			total++
			if (static && total > MaxDelegations) || depth > MaxDelegationDepth || !identifier.MatchString(item.Key) ||
				keys[item.Key] || (item.Role != "" && !ValidRoleKey(item.Role)) ||
				strings.TrimSpace(item.Goal) == "" || len(item.Goal) > 3000 || len(item.Outputs) == 0 ||
				len(item.Outputs) > 16 || len(item.Inputs) > 32 || len(item.Steps) > 32 {
				return fmt.Errorf("invalid or oversized delegation %q", item.Key)
			}
			keys[item.Key] = true
			for _, input := range item.Inputs {
				if !slices.Contains(inputs, input) {
					return fmt.Errorf("delegation %q exceeds its input scope", item.Key)
				}
			}
			for _, output := range item.Outputs {
				if !identifier.MatchString(output) || (depth > 1 && !slices.Contains(outputs, output)) {
					return fmt.Errorf("delegation %q exceeds its output scope", item.Key)
				}
			}
			if err := verify(item.Children, item.Inputs, item.Outputs, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return verify(def.Delegations, def.Inputs, def.Outputs, 1)
}

// ValidateProposal makes every declared output explicit and rejects out-of-scope
// inputs and outputs before the root considers a proposal for dispatch.
func ValidateProposal(goal Subgoal, steps []Step) ([]Step, error) {
	return ValidateProposalWithPrior(goal, steps, nil)
}

// A worker can reference verified earlier rounds. The final plan still
// resolves those dependencies against the actual producing steps.
func ValidateProposalWithPrior(goal Subgoal, steps []Step, prior []string) ([]Step, error) {
	if len(steps) > 32 {
		return nil, fmt.Errorf("a plan requires between 1 and 32 steps")
	}
	for _, step := range steps {
		for _, output := range step.Outputs {
			if !slices.Contains(goal.Outputs, output) {
				return nil, fmt.Errorf("proposal %q added an undeclared output", goal.Key)
			}
		}
	}
	return validateCombined(Definition{Inputs: goal.Inputs, Outputs: goal.Outputs}, steps, prior)
}
