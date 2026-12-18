package execution

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/capability"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func checkSteps(role db.AgentRole, steps []taskplan.Step) error {
	for _, step := range steps {
		if !role.Allows(step.Operation) || step.Skill != nil && !role.Allows("use_skill") {
			return stalled("tool_denied: " + step.Operation)
		}
	}
	return nil
}

func filePrompt(role db.AgentRole) string {
	var lines []string
	for _, line := range strings.Split(fileOperations, "\n") {
		name, _, ok := strings.Cut(strings.TrimPrefix(line, "- "), ":")
		if ok && role.Allows(name) {
			lines = append(lines, line)
		}
	}
	return "\n" + strings.Join(lines, "\n")
}

func hasTool(tools []llm.ToolSchema, name string) bool {
	return slices.ContainsFunc(tools, func(t llm.ToolSchema) bool { return t.Name == name })
}

// Each file contract is callable by name for a single proposal. The batch
// tool uses the same filtered set for its enum and server-side validation.
func fileTools(role db.AgentRole) []llm.ToolSchema {
	type schema = map[string]any
	var tools []llm.ToolSchema
	for _, f := range capability.Files() {
		if !role.Allows(f.Name) {
			continue
		}
		text := schema{"type": "string"}
		names := func(min, max int) schema {
			return schema{"type": "array", "items": text, "minItems": min, "maxItems": max}
		}
		props := schema{"key": text, "outputs": names(f.Outputs, f.Outputs), "after": names(0, 32)}
		required := []string{"key", "outputs"}
		if f.MaxInputs > 0 {
			props["inputs"] = names(f.MinInputs, f.MaxInputs)
			required = append(required, "inputs")
		}
		if f.Parameter != "" {
			props[f.Parameter] = text
			required = append(required, f.Parameter)
		}
		tools = append(tools, llm.ToolSchema{Name: f.Name, Description: "Propose one file operation: " + f.Summary, InputSchema: schema{"type": "object", "properties": props, "required": required, "additionalProperties": false}})
	}
	return tools
}

func scopedTools(role db.AgentRole, tools []llm.ToolSchema) []llm.ToolSchema {
	var out []llm.ToolSchema
	for _, tool := range tools {
		if tool.Name == "submit_steps" {
			files := fileTools(role)
			if len(files) == 0 {
				continue
			}
			var names []string
			for _, f := range files {
				names = append(names, f.Name)
			}
			props := tool.InputSchema["properties"].(map[string]any)
			step := props["steps"].(map[string]any)["items"].(map[string]any)
			step["properties"].(map[string]any)["operation"].(map[string]any)["enum"] = names
			out = append(out, files...)
		}
		if role.Allows(tool.Name) {
			out = append(out, tool)
		}
	}
	return out
}

func singleFileReply(name, raw string, allowed map[string]any) string {
	var args map[string]json.RawMessage
	if _, err := plannerJSON(raw); err != nil || json.Unmarshal([]byte(raw), &args) != nil {
		return rejectedTool
	}
	for k := range args {
		if _, ok := allowed[k]; !ok {
			return rejectedTool
		}
	}
	var step taskplan.Step
	if json.Unmarshal([]byte(raw), &step) != nil || step.Key == "" || len(step.Outputs) == 0 {
		return rejectedTool
	}
	step.Operation = name
	body, _ := json.Marshal(decision{Steps: []taskplan.Step{step}})
	return string(body)
}

// Text fallback and replayed replies pass the same gate as native calls.
func allowedDecision(d decision, tools []llm.ToolSchema) bool {
	// Lifecycle commands are only valid during a planner wake and must
	// pass validControl against the current intents instead.
	if d.control() != "" || len(d.Steps) > 0 && len(d.Workers) > 0 {
		return false
	}
	if d.Browser != nil && !hasTool(tools, "playwright_cli") {
		return false
	}
	if d.Search != "" && !hasTool(tools, "search_project") || d.Wait != "" && !hasTool(tools, "request_input") ||
		len(d.Read) > 0 && !hasTool(tools, "read_files") || len(d.Workers) > 0 && !hasTool(tools, "add_intent") {
		return false
	}
	if len(d.Steps) > 0 {
		if !hasTool(tools, "submit_steps") && (len(d.Steps) != 1 || d.More) {
			return false
		}
		for _, s := range d.Steps {
			if s.Skill != nil || s.Capability != nil || !hasTool(tools, s.Operation) {
				return false
			}
		}
	}
	return true
}

func scopePrompt(req *llm.CompletionRequest, role db.AgentRole) {
	var names []string
	for _, tool := range req.Tools {
		names = append(names, tool.Name)
	}
	for i, part := range req.System {
		part = strings.ReplaceAll(part, fileOperations, filePrompt(role))
		for _, name := range capability.AllAgentTools() {
			if !slices.Contains(names, name) {
				part = strings.ReplaceAll(part, name, "受限操作")
			}
		}
		req.System[i] = part
	}
	instruction := "仅可使用本轮工具。文本协议也必须遵守同一范围。"
	if role.Kind == "worker" {
		instruction += "单个文件工具的参数省略 operation。"
	}
	req.System = append(req.System, instruction+"可用工具 "+strings.Join(names, ", "))
}
