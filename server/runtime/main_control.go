package runtimeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
)

type mainControlArgs struct {
	Goal        *string  `json:"goal"`
	Description *string  `json:"description"`
	Summary     string   `json:"summary"`
	MaxWorkers  int      `json:"max_workers"`
	IntentID    int64    `json:"intent_id"`
	Action      string   `json:"action"`
	Message     string   `json:"message"`
	Goals       []string `json:"goals"`
	Hints       []string `json:"hints"`
	Constraints []struct {
		Mode string `json:"mode"`
		Rule string `json:"rule"`
	} `json:"constraints"`
}

// mainControlTools lets the task Main session manage this exploration.
// Catalog assembly calls this with expID 0; handlers reject missing tasks.
func (a *aegissAPI) mainControlTools(expID int64) []actool.CoreTool {
	str := map[string]any{"type": "string"}
	integer := map[string]any{"type": "integer", "minimum": 1}
	workers := map[string]any{"type": "integer", "minimum": 1, "maximum": db.MaxExplorationWorkers}
	var tools []actool.CoreTool
	add := func(name, desc string, readOnly bool, props map[string]any, required ...string) {
		schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
		if len(required) > 0 {
			schema["required"] = required
		}
		tools = append(tools, actool.Build(actool.Spec{
			Name: name, Description: desc, Schema: schema,
			ReadOnly:   func(json.RawMessage) bool { return readOnly },
			Concurrent: func(json.RawMessage) bool { return readOnly },
			Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
				return permission.Allowed()
			},
			Run: func(ctx context.Context, raw json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
				if expID <= 0 || a == nil || a.store == nil {
					return actool.Errorf("task control is unavailable"), nil
				}
				var args mainControlArgs
				var fields map[string]json.RawMessage
				if json.Unmarshal(raw, &fields) != nil || fields == nil || json.Unmarshal(raw, &args) != nil {
					return actool.Errorf("invalid arguments"), nil
				}
				for key, value := range fields {
					if props[key] == nil || string(value) == "null" {
						return actool.Errorf("invalid argument: " + key), nil
					}
				}
				for _, key := range required {
					if fields[key] == nil {
						return actool.Errorf("missing argument: " + key), nil
					}
				}
				if ctx.Err() != nil {
					return actool.Result{}, ctx.Err()
				}
				value, err := a.runMainControlTool(ctx, expID, name, args)
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				data, err := json.Marshal(value)
				if err != nil {
					return actool.Result{}, err
				}
				return actool.Text(string(data)), nil
			},
		}))
	}
	add("get_task_status", "Read this task's status, goal, description, worker limit, planner phase, and progress counts.", true, map[string]any{})
	add("update_task", "Revise this task's goal and/or description. The task must be open or paused.", false, map[string]any{"goal": str, "description": str})
	add("pause_task", "Pause this task if it is open.", false, map[string]any{})
	add("resume_task", "Resume this task if it is paused.", false, map[string]any{})
	add("restart_task", "Restart this task in place if it is achieved, failed, or cancelled.", false, map[string]any{})
	add("resize_task", "Set the worker concurrency limit on this open or paused task.", false, map[string]any{"max_workers": workers}, "max_workers")
	add("control_worker", "Pause, resume, retry a blocked/stopped/exhausted worker intent, or steer a running one with message.", false, map[string]any{
		"intent_id": integer,
		"action":    map[string]any{"type": "string", "enum": []string{"pause", "resume", "retry", "steer"}},
		"message":   str,
	}, "intent_id", "action")
	add("revise_and_restart", "Revise this task and hand it back to the Planner. Restarts achieved, failed, or cancelled tasks first, then updates details, adds goals/hints/constraints, resumes if paused, and wakes the Planner.", false, map[string]any{
		"goal":        str,
		"description": str,
		"goals":       map[string]any{"type": "array", "items": str, "maxItems": 16},
		"hints":       map[string]any{"type": "array", "items": str, "maxItems": 16},
		"constraints": map[string]any{"type": "array", "maxItems": 16, "items": map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"mode", "rule"},
			"properties": map[string]any{"mode": map[string]any{"type": "string", "enum": []string{"allow", "deny"}}, "rule": str},
		}},
		"max_workers": workers,
	})
	return tools
}

func (a *aegissAPI) runMainControlTool(ctx context.Context, expID int64, name string, in mainControlArgs) (any, error) {
	if name == "resume_task" || name == "restart_task" || name == "revise_and_restart" {
		if a.live == nil || !a.live.lifecycle.TryRLock() {
			return nil, db.ErrAegissConflict
		}
		defer a.live.lifecycle.RUnlock()
	}
	exp, err := a.store.GetExploration(ctx, expID)
	if err != nil {
		return nil, err
	}
	if exp == nil {
		return nil, errors.New("task not found")
	}
	switch name {
	case "get_task_status":
		return a.mainTaskStatus(exp), nil
	case "update_task":
		if in.Goal == nil && in.Description == nil {
			return nil, errors.New("goal or description required")
		}
		if in.Goal != nil && !boundedText(strings.TrimSpace(*in.Goal), 12000) {
			return nil, errors.New("invalid goal")
		}
		if in.Description != nil && *in.Description != "" && !boundedText(*in.Description, 24000) {
			return nil, errors.New("invalid description")
		}
		updated, err := a.store.UpdateExplorationDetails(ctx, expID, in.Goal, in.Description)
		if err != nil {
			return nil, err
		}
		a.wakeMainPlanner(expID, "MainAgent updated task details")
		return a.mainTaskStatus(updated), nil
	case "pause_task":
		if exp.Status != "open" {
			return nil, errors.New("open task required")
		}
		if err := a.live.Pause(expID); err != nil {
			return nil, err
		}
	case "resume_task":
		if exp.Status != "paused" {
			return nil, errors.New("paused task required")
		}
		if err := a.live.Resume(expID); err != nil {
			return nil, err
		}
		a.live.Start(a.appCtx, exp)
	case "restart_task":
		if _, err := a.live.Restart(ctx, a.appCtx, expID); err != nil {
			return nil, err
		}
	case "resize_task":
		if err := a.live.ResizeWorkers(ctx, expID, in.MaxWorkers); err != nil {
			return nil, err
		}
	case "control_worker":
		return a.mainControlWorker(ctx, exp, in)
	case "revise_and_restart":
		return a.mainReviseAndRestart(ctx, exp, in)
	default:
		return nil, errors.New("unknown task control")
	}
	updated, err := a.store.GetExploration(ctx, expID)
	if err != nil || updated == nil {
		return nil, fmt.Errorf("action accepted, refresh task #%d to verify status", expID)
	}
	return a.mainTaskStatus(updated), nil
}

func (a *aegissAPI) mainTaskStatus(exp *db.Exploration) map[string]any {
	out := map[string]any{
		"task_id": exp.ID, "status": exp.Status, "goal": exp.Goal, "description": exp.Description,
		"max_workers": exp.MaxWorkers, "goals": exp.Goals, "met": exp.Met, "running": exp.Running, "blocked": exp.Blocked,
	}
	if a.live != nil {
		out["planner_phase"] = a.live.PlannerPhase(exp.ID)
	}
	return out
}

func (a *aegissAPI) wakeMainPlanner(expID int64, detail string) {
	if a.live == nil {
		return
	}
	a.live.Wake(expID, agentrt.TriggerEvent{Kind: "hint", Detail: detail})
	if a.broadcaster != nil {
		a.broadcaster.PublishStatus(expStreamKey(expID), StreamStatus{Status: "open"})
	}
}

func (a *aegissAPI) mainControlWorker(ctx context.Context, exp *db.Exploration, in mainControlArgs) (any, error) {
	if exp.Status != "open" {
		return nil, errors.New("open task required")
	}
	n, err := a.store.ExplorationGraph(exp.ID).GetNode(ctx, in.IntentID)
	if err != nil {
		return nil, err
	}
	if n == nil || n.Kind != db.NodeKindIntent {
		return nil, errors.New("intent not found in this task")
	}
	switch in.Action {
	case "pause":
		err = a.live.PauseIntent(ctx, exp.ID, in.IntentID)
	case "resume":
		err = a.live.ResumeIntent(ctx, exp.ID, in.IntentID)
	case "retry":
		err = a.live.RerunIntent(ctx, exp.ID, in.IntentID)
	case "steer":
		if !boundedText(strings.TrimSpace(in.Message), 3000) {
			return nil, errors.New("steering message required")
		}
		err = a.live.SteerIntent(exp.ID, in.IntentID, in.Message)
	default:
		return nil, errors.New("unknown worker action")
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"task_id": exp.ID, "intent_id": in.IntentID, "accepted": in.Action}, nil
}

func (a *aegissAPI) mainReviseAndRestart(ctx context.Context, exp *db.Exploration, in mainControlArgs) (any, error) {
	if in.Goal != nil && !boundedText(strings.TrimSpace(*in.Goal), 12000) {
		return nil, errors.New("invalid goal")
	}
	if in.Description != nil && *in.Description != "" && !boundedText(*in.Description, 24000) {
		return nil, errors.New("invalid description")
	}
	if in.MaxWorkers < 0 || in.MaxWorkers > db.MaxExplorationWorkers {
		return nil, errors.New("invalid worker count")
	}
	for _, goal := range in.Goals {
		if !boundedText(strings.TrimSpace(goal), 3000) {
			return nil, errors.New("invalid goal summary")
		}
	}
	for _, hint := range in.Hints {
		if !boundedText(strings.TrimSpace(hint), 3000) {
			return nil, errors.New("invalid hint")
		}
	}
	for _, c := range in.Constraints {
		if (c.Mode != "allow" && c.Mode != "deny") || !boundedText(strings.TrimSpace(c.Rule), 3000) {
			return nil, errors.New("invalid constraint")
		}
	}

	restarted := false
	var reopen *db.RestartResult
	switch exp.Status {
	case "achieved", "failed", "cancelled":
		if a.live == nil {
			return nil, errors.New("engine unavailable")
		}
		res, err := a.live.reopenWithoutStart(ctx, exp.ID)
		if err != nil {
			return nil, err
		}
		reopen = res
		exp = res.Exploration
		restarted = true
	case "open", "paused":
	default:
		return nil, fmt.Errorf("task is %s", exp.Status)
	}

	if in.Goal != nil || in.Description != nil {
		updated, err := a.store.UpdateExplorationDetails(ctx, exp.ID, in.Goal, in.Description)
		if err != nil {
			return nil, err
		}
		exp = updated
	}
	if in.MaxWorkers > 0 {
		if err := a.live.ResizeWorkers(ctx, exp.ID, in.MaxWorkers); err != nil {
			return nil, err
		}
	}

	graph := a.store.ExplorationGraph(exp.ID)
	goalIDs := make([]int64, 0, len(in.Goals))
	for _, summary := range in.Goals {
		id, err := graph.AddNode(ctx, db.NodeKindGoal, map[string]any{"summary": strings.TrimSpace(summary)}, 0, db.StateGoalOpen, "mainagent")
		if err != nil {
			return nil, err
		}
		goalIDs = append(goalIDs, id)
	}
	hintIDs := make([]int64, 0, len(in.Hints))
	for _, summary := range in.Hints {
		id, err := graph.AddNode(ctx, db.NodeKindHint, map[string]any{"summary": strings.TrimSpace(summary)}, 0, "active", "mainagent")
		if err != nil {
			return nil, err
		}
		hintIDs = append(hintIDs, id)
	}
	constraintIDs := make([]int64, 0, len(in.Constraints))
	for _, c := range in.Constraints {
		id, err := graph.AddConstraint(ctx, c.Mode, strings.TrimSpace(c.Rule))
		if err != nil {
			return nil, err
		}
		constraintIDs = append(constraintIDs, id)
	}

	if updated, err := a.store.GetExploration(ctx, exp.ID); err != nil || updated == nil {
		return nil, fmt.Errorf("revision accepted, refresh task #%d to verify status", exp.ID)
	} else {
		exp = updated
	}
	if restarted {
		reopen.Exploration = exp
		if a.beforeRuntimeStart != nil {
			a.beforeRuntimeStart()
		}
		a.live.startRestarted(a.appCtx, reopen, true)
	} else if exp.Status == "paused" {
		if err := a.live.Resume(exp.ID); err != nil {
			return nil, err
		}
		a.live.Start(a.appCtx, exp)
	}
	a.wakeMainPlanner(exp.ID, "MainAgent revised task")
	updated, err := a.store.GetExploration(ctx, exp.ID)
	if err != nil || updated == nil {
		return nil, fmt.Errorf("revision accepted, refresh task #%d to verify status", exp.ID)
	}
	out := a.mainTaskStatus(updated)
	out["restarted"] = restarted
	out["goal_ids"] = goalIDs
	out["hint_ids"] = hintIDs
	out["constraint_ids"] = constraintIDs
	out["planner"] = "awakened"
	return out, nil
}
