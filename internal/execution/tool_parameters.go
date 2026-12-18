package execution

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

func reviewTool(ids []string) llm.ToolSchema {
	type schema = map[string]any
	return llm.ToolSchema{Name: "review_evidence", Description: "根据真实执行回执和成果片段提交验收意见。", InputSchema: schema{
		"type": "object", "additionalProperties": false, "required": []string{"decision", "reason", "cites"},
		"properties": schema{"decision": schema{"type": "string", "enum": []string{"pass", "fail", "inconclusive"}}, "reason": schema{"type": "string"}, "cites": schema{"type": "array", "items": schema{"type": "string", "enum": ids}, "maxItems": 16}}}}
}

// Build an editable projection from real tool schemas. No example identifiers,
// evidence, file names or worker keys are published in the project catalog.
type ToolParameter struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	Choices     any    `json:"enum,omitempty"`
	MaxLength   int    `json:"maxLength,omitempty"`
}

func ToolParameters() map[string]map[string]ToolParameter {
	role := db.AgentRole{Kind: "planner"}
	all := scopedTools(role, decisionTools(false, true))
	all = append(all, scopedTools(db.AgentRole{Kind: "worker"}, decisionTools(true, true))...)
	all = append(all, lookupTool, browserTool(false), proofRequest{}.tool(), reviewTool(nil))
	for _, stage := range []string{"plan", "extract", "synthesize", "audit"} {
		all = append(all, reportTool(stage))
	}
	for _, state := range []string{"running", "done"} {
		all = append(all, workTools(role, &workState{Intents: []intentView{{Status: state}}}, nil)...)
	}
	out := map[string]map[string]ToolParameter{}
	for _, tool := range all {
		if out[tool.Name] == nil {
			out[tool.Name] = map[string]ToolParameter{}
		}
		props, _ := tool.InputSchema["properties"].(map[string]any)
		for name, raw := range props {
			prop := raw.(map[string]any)
			p := ToolParameter{Type: prop["type"].(string)}
			p.Description, _ = prop["description"].(string)
			p.MaxLength, _ = prop["maxLength"].(int)
			if name == "decision" || p.Type == "boolean" {
				p.Choices = prop["enum"]
			}
			out[tool.Name][name] = p
		}
	}
	return out
}

func ValidToolParameters(settings db.ToolSettings) bool {
	catalog := ToolParameters()
	for name, override := range settings {
		for key, setting := range override.Parameters {
			p, ok := catalog[name][key]
			if !ok || len(setting.Description) > 1200 || strings.ContainsRune(setting.Description, 0) {
				return false
			}
			if setting.Default == nil {
				continue
			}
			switch v := setting.Default.(type) {
			case string:
				if p.Type != "string" || len(v) > 12000 || strings.ContainsRune(v, 0) || p.MaxLength > 0 && utf8.RuneCountInString(v) > p.MaxLength {
					return false
				}
				if choices, ok := p.Choices.([]string); ok && !slices.Contains(choices, v) {
					return false
				}
			case bool:
				if p.Type != "boolean" {
					return false
				}
				if choices, ok := p.Choices.([]bool); ok && !slices.Contains(choices, v) {
					return false
				}
			case float64:
				if p.Type != "number" && (p.Type != "integer" || math.Trunc(v) != v) {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

// Only copy the edited layers. Several tools and roles share schema fragments.
func decorateParameters(schema map[string]any, settings map[string]db.ParameterSetting) map[string]any {
	if len(settings) == 0 {
		return schema
	}
	base, _ := schema["properties"].(map[string]any)
	props := maps.Clone(base)
	for key, setting := range settings {
		p, ok := base[key].(map[string]any)
		if !ok {
			continue
		}
		field := maps.Clone(p)
		if text := strings.TrimSpace(setting.Description); text != "" {
			field["description"] = text
		}
		if setting.Default != nil && field["type"] != "object" && field["type"] != "array" {
			field["default"] = setting.Default
		}
		props[key] = field
	}
	out := maps.Clone(schema)
	out["properties"] = props
	return out
}

func injectDefaults(schema map[string]any, input json.RawMessage) json.RawMessage {
	var args map[string]json.RawMessage
	changed := false
	props, _ := schema["properties"].(map[string]any)
	for key, raw := range props {
		prop, _ := raw.(map[string]any)
		value := prop["default"]
		if value == nil {
			continue
		}
		if args == nil {
			if json.Unmarshal(input, &args) != nil || args == nil {
				return input
			}
		}
		switch string(args[key]) {
		case "", "null", `""`:
			b, err := json.Marshal(value)
			if err != nil {
				return input
			}
			args[key] = b
			changed = true
		}
	}
	if !changed {
		return input
	}
	b, _ := json.Marshal(args)
	return b
}

// A text-only provider has no tool name. Infer only unambiguous commands,
// never a lifecycle action from a bare summary or a missing discriminator.
func (set *ToolSet) textDefaults(text string) string {
	if len(set.role.Settings) == 0 {
		return text
	}
	raw, err := plannerJSON(text)
	if err != nil {
		return text
	}
	fields := map[string]json.RawMessage{}
	if raw[0] == '[' {
		fields["steps"] = json.RawMessage(raw)
	} else if json.Unmarshal([]byte(raw), &fields) != nil {
		return text
	}
	var tool string
	for key, name := range map[string]string{
		"browser": "playwright_cli", "read": "read_files", "wait": "request_input", "search": "search_project",
		"workers": "add_intent", "kill": "kill_work", "steer": "steer_work",
		"inspect": "get_worker_output", "wait_work": "wait_work", "execute": "execute_plan",
	} {
		if fields[key] != nil {
			if tool != "" {
				return text
			}
			tool = name
		}
	}
	if tool == "" && fields["steps"] != nil {
		tool = "submit_steps"
	}
	if tool == "" && len(set.tools) == 1 {
		switch name := set.tools[0].Name(); name {
		case "review_evidence", "compare_sources", "extract_source":
			tool = name
		}
	}
	if tool == "" {
		return text
	}
	schemas := map[string]map[string]any{}
	for _, t := range set.tools {
		schemas[t.Name()] = t.InputSchema()
	}
	changed := false
	if tool == "submit_steps" {
		var steps []json.RawMessage
		if json.Unmarshal(fields["steps"], &steps) == nil {
			for i, step := range steps {
				var op struct {
					Operation string `json:"operation"`
				}
				if json.Unmarshal(step, &op) != nil {
					return text
				}
				if schema := schemas[op.Operation]; schema != nil && op.Operation != "submit_steps" {
					next := injectDefaults(schema, step)
					if string(next) != string(step) {
						steps[i], changed = next, true
					}
				}
			}
			if changed {
				fields["steps"], _ = json.Marshal(steps)
			}
		}
	}
	body, _ := json.Marshal(fields)
	filled := injectDefaults(schemas[tool], body)
	if !changed && string(filled) == string(body) {
		return text
	}
	return string(filled)
}
