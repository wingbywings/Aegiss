package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

// ToolSet contains only the handlers assembled for one agent and one turn.
// A name in the project catalog never grants access to a handler on its own.
type ToolSet struct {
	role  db.AgentRole
	tools []actool.CoreTool
}

func NewToolSet(role db.AgentRole) *ToolSet { return &ToolSet{role: role} }

func (set *ToolSet) Bind(schema llm.ToolSchema, readOnly bool, run func(context.Context, json.RawMessage) (string, error)) {
	if !set.role.Allows(schema.Name) {
		return
	}
	if desc := strings.TrimSpace(set.role.Settings[schema.Name].Description); desc != "" {
		schema.Description = desc
	}
	schema.InputSchema = decorateParameters(schema.InputSchema, set.role.Settings[schema.Name].Parameters)
	set.tools = append(set.tools, actool.Build(actool.Spec{
		Name: schema.Name, Description: schema.Description, Schema: schema.InputSchema,
		ReadOnly: func(json.RawMessage) bool { return readOnly },
		Run: func(ctx context.Context, input json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			raw, err := run(ctx, input)
			if err != nil {
				return actool.Result{}, err
			}
			return actool.Text(raw), nil
		},
	}))
}
func (set *ToolSet) Schemas() []llm.ToolSchema {
	var out []llm.ToolSchema
	for _, t := range set.tools {
		out = append(out, llm.ToolSchema{Name: t.Name(), Description: t.Description(), InputSchema: t.InputSchema()})
	}
	return out
}
func (set *ToolSet) Call(ctx context.Context, name string, input json.RawMessage) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	for _, t := range set.tools {
		if name != t.Name() {
			continue
		}
		schema := t.InputSchema()
		raw, err := plannerJSON(string(input))
		if err != nil || len(raw) > 128<<10 || !strings.HasPrefix(raw, "{") {
			return "", errors.New(rejectedTool)
		}
		input = injectDefaults(schema, input)
		if len(input) > 128<<10 || actool.ValidateInput(schema, input) != nil {
			return "", errors.New(rejectedTool)
		}
		var args any
		if json.Unmarshal(input, &args) != nil || !matchesContract(schema, args) {
			return "", errors.New(rejectedTool)
		}
		result, err := t.Call(ctx, input, &actool.ToolContext{AgentID: set.role.Key})
		if err != nil {
			return "", err
		}
		if result.IsError {
			return "", errors.New(rejectedTool)
		}
		return result.Flatten(), nil
	}
	return "", stalled("tool_denied: " + name)
}

// Norma checks primitive types. Our in-memory schemas also use typed
// required lists, closed objects, enums and per-turn array limits.
func matchesContract(schema map[string]any, value any) bool {
	switch v := value.(type) {
	case map[string]any:
		required, _ := schema["required"].([]string)
		for _, key := range required {
			if _, ok := v[key]; !ok {
				return false
			}
		}
		fields, _ := schema["properties"].(map[string]any)
		for key, item := range v {
			field, ok := fields[key].(map[string]any)
			if !ok {
				return false
			}
			// Norma already checked the array and string types. Validate
			// upload membership in checkAssignment after stripping references
			// to existing context that the model mistook for uploads.
			if key != "input_versions" && !matchesContract(field, item) {
				return false
			}
		}
	case []any:
		if n, ok := schema["maxItems"].(int); ok && len(v) > n {
			return false
		}
		if n, ok := schema["minItems"].(int); ok && len(v) < n {
			return false
		}
		items, _ := schema["items"].(map[string]any)
		for _, item := range v {
			if !matchesContract(items, item) {
				return false
			}
		}
	case string:
		if enum, ok := schema["enum"].([]string); ok && !slices.Contains(enum, v) {
			return false
		}
		if n, ok := schema["minLength"].(int); ok && len([]rune(v)) < n {
			return false
		}
	case bool:
		if enum, ok := schema["enum"].([]bool); ok && !slices.Contains(enum, v) {
			return false
		}
	}
	return true
}

// The model produces a typed command. The scheduler performs the command
// only after the task's own scope and dependency checks succeed.
func commandTools(role db.AgentRole, schemas []llm.ToolSchema) *ToolSet {
	set := NewToolSet(role)
	for _, schema := range schemas {
		readOnly := slices.Contains([]string{"read_files", "search_project", "get_worker_output", "wait_work"}, schema.Name)
		set.Bind(schema, readOnly, func(_ context.Context, input json.RawMessage) (string, error) {
			raw := commandReply(schema, input)
			if raw == rejectedTool {
				return "", errors.New(rejectedTool)
			}
			return raw, nil
		})
	}
	return set
}

func (set *ToolSet) reply(ctx context.Context, message llm.Message) string {
	uses := message.ToolUses()
	if len(uses) == 0 {
		return set.textDefaults(message.Text())
	}
	if len(uses) != 1 || len(uses[0].Input) > 128<<10 {
		return rejectedTool
	}
	result, err := set.Call(ctx, uses[0].Name, uses[0].Input)
	if err != nil {
		return rejectedTool
	}
	return result
}

// Host-bound tools have no model-controlled arguments. Their closure only
// sees the owner's selected resources, never a path or project ID from a reply.
func BoundTool[T any](ctx context.Context, role db.AgentRole, name string, run func() (T, error)) (T, error) {
	return invokeBound(ctx, role, name, true, run)
}

func invokeBound[T any](ctx context.Context, role db.AgentRole, name string, readOnly bool, run func() (T, error)) (T, error) {
	var value T
	set := NewToolSet(role)
	set.Bind(llm.ToolSchema{Name: name, Description: fmt.Sprintf("Run assigned %s", name), InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}}, readOnly, func(context.Context, json.RawMessage) (string, error) {
		var err error
		value, err = run()
		return "", err
	})
	_, err := set.Call(ctx, name, json.RawMessage("{}"))
	return value, err
}
