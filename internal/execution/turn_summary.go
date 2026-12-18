package execution

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/internal/report"
)

// TurnSummary describes a proposal, never the outcome of executing it.
type TurnSummary struct {
	Chars      int      `json:"chars,omitempty"`
	Steps      int      `json:"steps,omitempty"`
	Workers    int      `json:"workers,omitempty"`
	Duplicates int      `json:"duplicates,omitempty"`
	Target     string   `json:"target,omitempty"`
	Kind       string   `json:"kind"`
	Items      []string `json:"items,omitempty"`
	Extra      int      `json:"extra,omitempty"`
	More       bool     `json:"more,omitempty"`
}

// Redact decoded values before shortening them. A cut through a credential
// would otherwise prevent the final response redactor from finding it.
func TurnExcerpt(value string, redact func(string) string) string {
	lower := strings.ToLower(value)
	for _, marker := range []string{"<think", "</think", "<analysis", "</analysis", "<reasoning", "</reasoning", "<|", "```"} {
		if strings.Contains(lower, marker) {
			return ""
		}
	}
	text := strings.Join(strings.Fields(redact(value)), " ")
	if chars := []rune(text); len(chars) > 160 {
		return string(chars[:160]) + "…"
	}
	return text
}

// SummarizeTurn only projects recognized task response formats. In particular,
// arbitrary prose and invalid responses must not be echoed to the user.
func SummarizeTurn(reply, reason string, redact func(string) string) TurnSummary {
	if strings.TrimSpace(reply) == "" {
		switch reason {
		case "model_call_failed", "model_transient", "model_timeout", "claim_superseded", "tools_unsupported":
			return TurnSummary{Kind: reason}
		}
		return TurnSummary{Kind: "empty"}
	}
	invalid := TurnSummary{Kind: "invalid", Chars: utf8.RuneCountInString(reply)}
	raw, err := plannerJSON(reply)
	if err != nil {
		if issue := decisionIssue(reply, ""); issue != "" {
			invalid.Kind = issue
		} else if strings.Contains(reply, "```") {
			invalid.Kind = "invalid_fence"
		} else if !strings.HasPrefix(strings.TrimSpace(reply), "{") && !strings.HasPrefix(strings.TrimSpace(reply), "[") {
			invalid.Kind = "non_json"
		}
		return invalid
	}
	var result TurnSummary
	add := func(value string) {
		if len(result.Items) == 3 {
			result.Extra++
			return
		}
		if text := TurnExcerpt(value, redact); text != "" {
			result.Items = append(result.Items, text)
		}
	}
	if verdict, ok := decodeVerdict(raw); ok {
		result.Kind = "review_evidence"
		add(verdict.Decision + " · " + verdict.Reason)
	} else if proof, ok := decodeProof(raw); ok {
		result.Kind = "goal_review"
		for _, gap := range proof.Gaps {
			add(gap)
		}
		for _, item := range proof.Proofs {
			add(item.Target + " · " + item.ID + " · " + item.Reason)
		}
	} else if d, err := decodeDecisionJSON(raw); err == nil {
		switch {
		case d.control() != "":
			result.Kind = d.control()
			add(d.Summary)
			for _, key := range []string{d.Kill, d.Steer, d.Inspect} {
				if key != "" {
					add(key)
				}
			}
			for _, g := range d.Workers {
				add(g.Key + " · " + g.Goal)
			}
		case d.Browser != nil:
			result.Kind = "playwright_cli"
			add(d.Browser.Command)
			result.Target = d.Browser.target(redact)
		case d.Search != "":
			result.Kind = "search_project"
			add(d.Search)
		case d.Wait != "":
			if !validInputQuestion(d.Wait) {
				return invalid
			}
			result.Kind = "wait"
			add(d.Wait)
		case len(d.Read) > 0:
			result.Kind = "read"
			for _, ref := range d.Read {
				add(ref)
			}
		case len(d.Workers)+len(d.Steps) > 0:
			result.Kind = "plan"
			result.Steps = len(d.Steps)
			result.Workers = len(d.Workers)
			owners := map[string]bool{}
			count := func(names []string) {
				for _, name := range names {
					if owners[name] {
						result.Duplicates++
					}
					owners[name] = true
				}
			}
			result.More = d.More
			if len(d.Steps) == 0 {
				result.Kind = "delegate"
			}
			for _, w := range d.Workers {
				count(w.Outputs)
				add(w.Key + " · " + w.Goal + " → " + strings.Join(w.Outputs, ", "))
			}
			for _, step := range d.Steps {
				count(step.Outputs)
				if step.Operation == "" || len(step.Outputs) == 0 {
					return invalid
				}
				text := step.Operation + " → " + strings.Join(step.Outputs, ", ")
				if step.Operation == "write_text" && len(step.Outputs) == 1 && step.Outputs[0] != "candidate.txt" {
					if preview := TurnExcerpt(step.Text, redact); preview != "" {
						text += " · " + preview
					}
				}
				add(text)
			}
		default:
			return invalid
		}
	} else {
		// Comparison agents have four distinct response schemas.
		var value struct {
			report.Brief
			report.Finding
			report.Summary
			AuditSummary report.Summary   `json:"summary"`
			Changes      string           `json:"changes"`
			Rows         []report.Finding `json:"rows"`
		}
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		if dec.Decode(&value) != nil {
			if issue := decisionIssue(reply, err.Error()); issue == "worker_step_fields" {
				invalid.Kind = issue
			}
			return invalid
		}
		switch {
		case value.Changes != "":
			result.Kind = "audit"
			add(value.Changes)
			add(value.AuditSummary.Conclusion)
		case value.Title != "":
			result.Kind = "brief"
			add(value.Title)
			for _, q := range value.Questions {
				add(q)
			}
		case value.Capability != "":
			result.Kind = "finding"
			add(value.Capability)
			add(value.Control)
			add(value.Scenario)
		case value.Conclusion != "":
			result.Kind = "summary"
			add(value.Conclusion)
			add(value.Tradeoffs)
			add(value.Limits)
		default:
			return invalid
		}
	}
	return result
}
