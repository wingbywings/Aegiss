package execution

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

// Accept exactly one response, never guess which of multiple plans to execute.
// A model can prepend prose to a fenced answer. No trailing instructions,
// multiple objects, duplicate keys or embedded extra fenced examples.
func plannerJSON(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	bad := errors.New("invalid_planner_json")
	if !json.Valid([]byte(s)) {
		const fence = "```"
		before, body, ok := strings.Cut(s, fence)
		if !ok || !strings.HasSuffix(body, fence) || strings.ContainsAny(before, "{[") {
			return "", bad
		}
		head, body, ok := strings.Cut(body, "\n")
		head = strings.TrimSpace(head)
		if !ok || head != "" && !strings.EqualFold(head, "json") || !strings.HasSuffix(body, fence) {
			return "", bad
		}
		s = strings.TrimSpace(strings.TrimSuffix(body, fence))
		if strings.Contains(s, fence) || !json.Valid([]byte(s)) {
			return "", bad
		}
	}
	if s[0] != '{' && s[0] != '[' {
		return "", bad
	}
	d := json.NewDecoder(strings.NewReader(s))
	var unique func(int) bool
	unique = func(depth int) bool {
		if depth > 32 {
			return false
		}
		t, err := d.Token()
		if err != nil {
			return false
		}
		if t != json.Delim('{') && t != json.Delim('[') {
			return true
		}
		keys := map[string]bool{}
		for d.More() {
			if t == json.Delim('{') {
				name, err := d.Token()
				key, ok := name.(string)
				key = strings.ToLower(key)
				if err != nil || !ok || keys[key] {
					return false
				}
				keys[key] = true
			}
			if !unique(depth + 1) {
				return false
			}
		}
		_, err = d.Token()
		return err == nil
	}
	if !unique(0) {
		return "", bad
	}
	return s, nil
}

func decodeDecision(raw string) (decision, error) {
	var d decision
	s, err := plannerJSON(raw)
	if err != nil {
		return d, err
	}
	return decodeDecisionJSON(s)
}

func decodeDecisionJSON(s string) (decision, error) {
	var d decision
	var err error
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	if s[0] == '[' {
		err = dec.Decode(&d.Steps)
	} else {
		err = dec.Decode(&d)
	}
	if err != nil {
		return decision{}, errors.New("invalid_planner_fields")
	}
	if len(d.Steps) > 32 {
		return decision{}, errors.New("invalid_planner_fields")
	}
	if d.Browser != nil && (!d.Browser.valid() || d.Search != "" || d.Wait != "" || d.More || d.Summary != "" || d.Goal != "" || d.control() != "" || len(d.Read)+len(d.Steps)+len(d.Workers) > 0) {
		return decision{}, errors.New("invalid_browser_action")
	}
	if err := d.validateControl(); err != nil {
		return decision{}, err
	}
	if d.Search != "" && (d.Wait != "" || d.More || len(d.Read)+len(d.Steps)+len(d.Workers) > 0) {
		return decision{}, errors.New("ambiguous_planner_action")
	}
	if d.Wait != "" && (len(d.Read)+len(d.Steps)+len(d.Workers) > 0 || d.More) || len(d.Read) > 0 && (len(d.Steps)+len(d.Workers) > 0 || d.More) {
		return decision{}, errors.New("ambiguous_planner_action")
	}
	return d, nil
}

func checkAssignment(def taskplan.Definition, d decision, prior []string) string {
	def.Delegations = d.Workers
	if taskplan.ValidateWorkerQueue(def) != nil {
		return "invalid_worker_scope"
	}
	taken := map[string]string{}
	if d.More {
		for _, name := range def.Outputs {
			taken[name] = "intermediate_overwrites_delivery"
		}
	}
	for _, name := range prior {
		taken[name] = "duplicate_output_owner"
	}
	for _, s := range d.Steps {
		for _, name := range s.Outputs {
			if issue := taken[name]; issue != "" {
				return issue
			}
			taken[name] = "duplicate_output_owner"
		}
	}
	for _, g := range d.Workers {
		for _, name := range g.Outputs {
			if issue := taken[name]; issue != "" {
				return issue
			}
			taken[name] = "duplicate_output_owner"
		}
	}
	return ""
}
