package runtimeapi

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

// This allowlist is shared by tools/list and tools/call. Never expose arbitrary
// expert tools (in particular platform configuration) via a client-supplied name.
type reactMCPTool struct {
	name, description, scope string
}

var reactMCPTools = []reactMCPTool{
	{"list_tasks", "List the latest 200 ReAct tasks shown in the workbench. Use task_id for ReAct tools only.", db.APIScopeRead},
	{"get_task", "Read a ReAct task's status, progress, deadline and summary.", db.APIScopeRead},
	{"get_task_graph", "Read a ReAct overview of goals, evidence, worker intents and blockers.", db.APIScopeRead},
	{"spawn_task", "Create a ReAct task in the workbench. Starts immediately unless auto_start is false.", db.APIScopeRunCreate},
	{"pause_task", "Pause an open ReAct task.", db.APIScopeRunCtrl},
	{"resume_task", "Resume a paused ReAct task.", db.APIScopeRunCtrl},
	{"cancel_task", "Cancel a ReAct task, only on explicit request.", db.APIScopeRunCtrl},
	{"restart_task", "Restart a cancelled, failed, or achieved ReAct task.", db.APIScopeRunCtrl},
	{"add_task_hint", "Send a short instruction to the planner of an open ReAct task.", db.APIScopeRunCtrl},
}

func (t reactMCPTool) allowed(c mcpCallerAuth) bool {
	if c.canWrite {
		return true
	}
	switch t.scope {
	case db.APIScopeRead:
		return c.canRead
	case db.APIScopeRunCreate:
		return c.canRunNew
	case db.APIScopeRunCtrl:
		return c.canRunCtrl
	}
	return false
}

func (t reactMCPTool) fields(c mcpCallerAuth) (map[string]any, []string) {
	type obj = map[string]any
	str := obj{"type": "string"}
	props := obj{"project_id": str}
	required := []string{}
	if c.scopedProject() == nil {
		required = append(required, "project_id")
	}
	switch t.name {
	case "list_tasks":
	case "spawn_task":
		props["goal"] = obj{"type": "string", "minLength": 1, "maxLength": 12000}
		props["description"] = obj{"type": "string", "maxLength": 24000}
		props["max_workers"] = obj{"type": "integer", "minimum": 1, "maximum": db.MaxExplorationWorkers}
		props["deadline_unix"] = obj{"type": "integer", "minimum": 1}
		props["auto_start"] = obj{"type": "boolean", "default": true}
		required = append(required, "goal")
	default:
		props["task_id"] = obj{"type": "integer", "minimum": 1}
		required = append(required, "task_id")
		if t.name == "add_task_hint" {
			props["summary"] = obj{"type": "string", "minLength": 1, "maxLength": 3000}
			required = append(required, "summary")
		}
	}
	return props, required
}

func (t reactMCPTool) schema(c mcpCallerAuth) map[string]any {
	type obj = map[string]any
	props, required := t.fields(c)
	return obj{"name": t.name, "description": t.description, "annotations": obj{"readOnlyHint": t.scope == db.APIScopeRead},
		"inputSchema": obj{"type": "object", "properties": props, "required": required, "additionalProperties": false}}
}

// Reject accidental mixing of file-workflow and ReAct arguments. In
// particular, null auto_start must not silently start a task.
func (t reactMCPTool) validInput(params json.RawMessage, args mcpCallArgs) bool {
	var call struct {
		Arguments map[string]json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(params, &call) != nil {
		return false
	}
	props, _ := t.fields(mcpCallerAuth{})
	for name, value := range call.Arguments {
		if props[name] == nil || string(value) == "null" {
			return false
		}
		switch name {
		case "max_workers":
			if args.MaxWorkers < 1 || args.MaxWorkers > db.MaxExplorationWorkers {
				return false
			}
		case "deadline_unix":
			if args.DeadlineUnix < 1 {
				return false
			}
		case "task_id":
			if args.TaskID.quoted {
				return false
			}
		}
	}
	return true
}

func (a *aegissAPI) callReAct(ctx context.Context, project int64, tool reactMCPTool, args mcpCallArgs) (any, error) {
	var err error
	in := expertArgs{Goal: args.Goal, Description: args.Description, MaxWorkers: args.MaxWorkers, DeadlineUnix: args.DeadlineUnix, AutoStart: args.AutoStart, Summary: args.Summary}
	if tool.name != "list_tasks" && tool.name != "spawn_task" {
		in.TaskID, err = strconv.ParseInt(args.TaskID.String(), 10, 64)
		if err != nil || in.TaskID <= 0 {
			return nil, errors.New("invalid ReAct task id")
		}
	}
	if tool.scope == db.APIScopeRunCtrl && tool.name != "add_task_hint" {
		policy, err := a.store.GetControlPolicy(ctx, project)
		if err != nil {
			return nil, err
		}
		effects := map[string]string{"pause_task": policy.Pause, "resume_task": policy.Resume, "cancel_task": policy.Cancel, "restart_task": policy.Resume}
		if effects[tool.name] != "allow" {
			return nil, db.ErrControlDenied
		}
	}
	if tool.name == "get_task" {
		exp, err := a.store.GetExploration(ctx, in.TaskID)
		if err != nil || exp == nil || exp.ProjectID != project {
			return nil, errors.New("task not found in this domain")
		}
		result := expertTaskResult(exp)
		result["goal"], result["description"], result["summary"] = exp.Goal, exp.Description, exp.Summary
		result["goals"], result["met"], result["blocked"], result["running"] = exp.Goals, exp.Met, exp.Blocked, exp.Running
		result["round_no"], result["deadline_unix"], result["updated_at"] = exp.RoundNo, exp.DeadlineUnix, exp.UpdatedAt
		return result, nil
	}
	if tool.name == "spawn_task" && strings.TrimSpace(args.Goal) == "" {
		return nil, errors.New("goal is required")
	}
	return a.runExpertTool(ctx, project, 0, tool.name, in)
}
