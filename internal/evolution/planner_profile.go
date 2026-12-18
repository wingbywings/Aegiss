package evolution

import (
	"slices"
	"strings"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

type PlannerProfile struct {
	Label          string `json:"label"`
	Guidance       string `json:"guidance,omitempty"`
	PreferredModel string `json:"preferred_model,omitempty"`
	Workflow       string `json:"workflow"`
}

func (p *PlannerProfile) Validate() error {
	p.Label = strings.TrimSpace(p.Label)
	p.Guidance = strings.TrimSpace(p.Guidance)
	p.PreferredModel = strings.TrimSpace(p.PreferredModel)
	p.Workflow = strings.TrimSpace(p.Workflow)
	if p.Workflow == "" {
		p.Workflow = "parallel"
	}
	if !bounded(p.Label, 120) || (p.Guidance != "" && !bounded(p.Guidance, 3000)) ||
		(p.PreferredModel != "" && !bounded(p.PreferredModel, 160)) ||
		(p.Workflow != "parallel" && p.Workflow != "serial") {
		return ErrInvalid
	}
	return nil
}

// ApplyWorkflow adds scheduling dependencies without changing operations or inputs.
func (p PlannerProfile) ApplyWorkflow(def taskplan.Definition, steps []taskplan.Step) ([]taskplan.Step, error) {
	plan, err := taskplan.ValidateCombined(def, steps)
	if err != nil || p.Workflow != "serial" {
		return plan, err
	}
	resolved := make(map[string]bool, len(plan))
	var previous string
	ordered := make([]taskplan.Step, 0, len(plan))
	for len(ordered) < len(plan) {
		for _, step := range plan {
			if resolved[step.Key] || slices.ContainsFunc(step.After, func(key string) bool { return !resolved[key] }) {
				continue
			}
			resolved[step.Key] = true
			if previous != "" {
				step.After = append(step.After, previous)
			}
			ordered = append(ordered, step)
			previous = step.Key
			break
		}
	}
	return taskplan.ValidateCombined(def, ordered)
}

type PlannerCaseResult struct {
	Case      string `json:"case"`
	Baseline  bool   `json:"baseline_passed"`
	Candidate bool   `json:"candidate_passed"`
}

type PlannerReport struct {
	Suite           string              `json:"suite"`
	Cases           []PlannerCaseResult `json:"cases"`
	BaselineMicros  int64               `json:"baseline_micros"`
	CandidateMicros int64               `json:"candidate_micros"`
	BaselineCost    int64               `json:"baseline_microusd"`
	CandidateCost   int64               `json:"candidate_microusd"`
	Complete        bool                `json:"complete"`
}

func (r PlannerReport) Result() string {
	if !r.Complete || len(r.Cases) < 3 {
		return "inconclusive"
	}
	var gain bool
	for _, c := range r.Cases {
		if !c.Candidate {
			return "rejected"
		}
		gain = gain || !c.Baseline
	}
	if !gain && r.CandidateCost >= r.BaselineCost {
		return "rejected"
	}
	return "qualified"
}
