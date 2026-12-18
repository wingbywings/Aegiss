// Package taskplan defines the file operations available to the standalone runtime.
package taskplan

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/wingbywings/Aegiss/internal/capability"
	"github.com/wingbywings/Aegiss/internal/evaluation"
	"github.com/wingbywings/Aegiss/internal/report"
)

const MaxBytes = capability.FileMaxBytes

type Step struct {
	Key        string          `json:"key"`
	Operation  string          `json:"operation"`
	Inputs     []string        `json:"inputs,omitempty"`
	Outputs    []string        `json:"outputs"`
	After      []string        `json:"after,omitempty"`
	Text       string          `json:"text,omitempty"`
	Column     string          `json:"column,omitempty"`
	Capability *capability.Ref `json:"capability,omitempty"`
	Skill      *SkillRef       `json:"skill,omitempty"`
}

type SkillRef struct {
	ID       string `json:"id"`
	Digest   string `json:"sha256"`
	Revision int64  `json:"review_revision"`
}

// AppTarget identifies historical App revisions. New definitions reject this field.
type AppTarget struct {
	Assessment int64  `json:"assessment_id,string"`
	Revision   string `json:"base_revision"`
	Path       string `json:"path"`
	Digest     string `json:"base_sha256"`
	Verifier   string `json:"verifier"`
	Check      string `json:"regression_check"`
}

type TaskOptions struct {
	Name     string   `json:"name,omitempty"`
	Remark   string   `json:"remark,omitempty"`
	Category string   `json:"category,omitempty"`
	Chain    []string `json:"chain,omitempty"`
	Timeout  int      `json:"timeout,omitempty"`
	Related  []string `json:"related,omitempty"`
}
type Definition struct {
	Options         *TaskOptions      `json:"options,omitempty"`
	Sources         []report.Source   `json:"public_sources,omitempty"`
	App             *AppTarget        `json:"app_target,omitempty"`
	Workers         int               `json:"workers,omitempty"`
	Description     string            `json:"description,omitempty"`
	AllowModelRead  bool              `json:"allow_model_read,omitempty"`
	Goal            string            `json:"goal"`
	Inputs          []string          `json:"input_versions,omitempty"`
	Constraints     []string          `json:"constraints,omitempty"`
	Outputs         []string          `json:"outputs,omitempty"`
	Criteria        []Criterion       `json:"criteria,omitempty"`
	Steps           []Step            `json:"steps,omitempty"`
	Skill           *SkillRef         `json:"skill,omitempty"`
	Delegations     []Subgoal         `json:"delegations,omitempty"`
	ContextEntities []string          `json:"context_entities,omitempty"`
	PlannerRole     string            `json:"planner_role,omitempty"`
	Evaluation      evaluation.Policy `json:"evaluation,omitempty,omitzero"`
	Research        *ResearchSource   `json:"research,omitempty"`
}

type ResearchSource struct {
	ForecastRun int64  `json:"forecast_run_id,string"`
	ForecastSHA string `json:"forecast_sha256"`
}

type Criterion struct {
	Output    string `json:"output,omitempty"`
	Expected  string `json:"expected,omitempty"`
	Column    string `json:"column,omitempty"`
	Key       string `json:"key"`
	Kind      string `json:"kind"`
	Validator string `json:"validator"`
	Required  bool   `json:"required"`
}

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,79}$`)

// SameActions ignores cosmetic names, ordering dependencies and server
// capability pins. They do not change the bytes produced by a file operation.
func SameActions(a, b []Step) bool {
	return slices.EqualFunc(a, b, func(x, y Step) bool {
		return x.Operation == y.Operation && x.Text == y.Text && x.Column == y.Column && slices.Equal(x.Inputs, y.Inputs) && slices.Equal(x.Outputs, y.Outputs)
	})
}

// Reports have a single machine-verifiable delivery contract. Do not allow
// supplied steps to fabricate their own sources or skip the fetch phase.
func (d Definition) IsReport() bool {
	return len(d.Sources) >= 2 && len(d.Sources) <= 6 && d.AllowModelRead && len(d.Inputs)+len(d.Steps)+len(d.Delegations)+len(d.ContextEntities) == 0 &&
		d.Skill == nil && d.App == nil && d.Research == nil &&
		len(d.Outputs) == 1 && d.Outputs[0] == report.Output &&
		len(d.Criteria) == 1 && d.Criteria[0].Required && d.Criteria[0].Key == "sources" && d.Criteria[0].Kind == "assertion" && d.Criteria[0].Validator == report.Validator
}

func (d Definition) CanReplan() bool {
	return d.Skill == nil && d.Research == nil && len(d.Delegations)+len(d.Steps) == 0
}

// OpenGoal identifies autonomous file work without an independent content
// contract.
func (d Definition) OpenGoal() bool {
	if !d.CanReplan() || d.App != nil || len(d.Sources) > 0 || d.Evaluation.Judge {
		return false
	}
	for _, c := range d.Criteria {
		if c.Required && (c.Validator == "orders.reconcile" || c.Validator == "text.equals" || c.Validator == "files.readable" && len(d.Outputs) > 0) {
			return false
		}
	}
	return true
}

// Validate resolves input references into dependencies and rejects unsupported
// acceptance criteria before the plan can be queued.
func Validate(def Definition, steps []Step) ([]Step, error) {
	if len(steps) > 32 {
		return nil, fmt.Errorf("a plan requires between 1 and 32 steps")
	}
	return ValidateCombined(def, steps)
}

// ValidateCombined checks the full dependency graph assembled from multiple
// validated proposals. A per-proposal step limit is not a worker limit.
func ValidateCombined(def Definition, steps []Step) ([]Step, error) {
	return validateCombined(def, steps, nil)
}

func validateCombined(def Definition, steps []Step, prior []string) ([]Step, error) {
	if len(steps) == 0 {
		return nil, fmt.Errorf("a plan requires at least one step")
	}
	plan := slices.Clone(steps)
	owners := make(map[string]string)
	keys := make(map[string]int)
	hasMerge := false
	for i, step := range plan {
		if !identifier.MatchString(step.Key) {
			return nil, fmt.Errorf("invalid step key at position %d", i+1)
		}
		if _, exists := keys[step.Key]; exists {
			return nil, fmt.Errorf("duplicate step key %q", step.Key)
		}
		keys[step.Key] = i
		manifest, valid := fileOperation(step)
		if !valid {
			return nil, fmt.Errorf("invalid parameters or operation for step %q", step.Key)
		}
		plan[i].Capability = &manifest.Ref
		if step.Skill != nil && (def.Skill == nil || *step.Skill != *def.Skill) {
			return nil, fmt.Errorf("unexpected skill reference for step %q", step.Key)
		}
		plan[i].Skill = def.Skill
		hasMerge = hasMerge || step.Operation == "merge_csv"
		for _, name := range step.Outputs {
			if !identifier.MatchString(name) || owners[name] != "" {
				return nil, fmt.Errorf("invalid or duplicate output name %q", name)
			}
			owners[name] = step.Key
		}
	}
	for i, step := range plan {
		deps := slices.Clone(step.After)
		for _, ref := range step.Inputs {
			kind, name, found := strings.Cut(ref, ":")
			switch {
			case found && kind == "input" && slices.Contains(def.Inputs, name):
				continue
			case found && kind == "artifact" && owners[name] != "":
				deps = append(deps, owners[name])
			case found && kind == "artifact" && slices.Contains(prior, name):
				continue
			default:
				return nil, fmt.Errorf("invalid input reference for step %q", step.Key)
			}
		}
		slices.Sort(deps)
		deps = slices.Compact(deps)
		for _, key := range deps {
			if _, exists := keys[key]; !exists {
				return nil, fmt.Errorf("unknown prerequisite %q", key)
			}
		}
		plan[i].After = deps
	}
	marks := make([]int, len(plan))
	var visit func(int) bool
	visit = func(index int) bool {
		if marks[index] != 0 {
			return marks[index] == 2
		}
		marks[index] = 1
		for _, key := range plan[index].After {
			if !visit(keys[key]) {
				return false
			}
		}
		marks[index] = 2
		return true
	}
	for i := range plan {
		if !visit(i) {
			return nil, fmt.Errorf("plan contains a dependency cycle")
		}
	}
	for _, name := range def.Outputs {
		if owners[name] == "" {
			return nil, fmt.Errorf("missing required output %q", name)
		}
	}
	for _, criterion := range def.Criteria {
		if criterion.Validator == report.Validator && !def.IsReport() {
			return nil, fmt.Errorf("invalid report definition")
		}
		if criterion.Required && criterion.Validator == "text.equals" && (criterion.Expected == "" || !slices.Contains(def.Outputs, criterion.Output)) {
			return nil, fmt.Errorf("invalid text target %q", criterion.Key)
		}
		if criterion.Required && (criterion.Kind != "assertion" || !supportedCriterion(criterion.Validator, hasMerge)) {
			return nil, fmt.Errorf("required criterion %q is unsupported by this plan", criterion.Key)
		}
	}
	return plan, nil
}

func supportedCriterion(name string, hasMerge bool) bool {
	return name == report.Validator || name == "text.equals" || name == "files.readable" || name == "orders.reconcile" && hasMerge
}

func validOperation(step Step) bool {
	_, valid := fileOperation(step)
	return valid
}

func fileOperation(step Step) (capability.FileCapability, bool) {
	manifest, known := capability.File(step.Operation, step.Capability)
	if !known || len(step.Inputs) < manifest.MinInputs || len(step.Inputs) > manifest.MaxInputs || len(step.Outputs) != manifest.Outputs {
		return manifest, false
	}
	switch manifest.Parameter {
	case "text":
		return manifest, len(step.Text) <= MaxBytes && step.Column == ""
	case "column":
		return manifest, strings.TrimSpace(step.Column) != "" && step.Text == ""
	default:
		return manifest, step.Text == "" && step.Column == ""
	}
}
