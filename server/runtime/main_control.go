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
	Goal        *string             `json:"goal"`
	Description *string             `json:"description"`
	Summary     string              `json:"summary"`
	MaxWorkers  int                 `json:"max_workers"`
	IntentID    int64               `json:"intent_id"`
	Action      string              `json:"action"`
	Message     string              `json:"message"`
	Goals       []string            `json:"goals"`
	Hints       []string            `json:"hints"`
	Constraints []db.ConstraintEdit `json:"constraints"`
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
				if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
					if err == nil {
						err = errors.New("expected a JSON object")
					}
					return actool.Errorf("invalid arguments: " + err.Error()), nil
				}
				if err := json.Unmarshal(raw, &args); err != nil {
					return actool.Errorf("invalid arguments: " + err.Error()), nil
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
	add("revise_and_restart", "Revise this task and hand it back to the Planner. Applies all edits atomically before waking the Planner. Replacing the goal, description or constraints starts a new revision and requires fresh evidence.", false, map[string]any{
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
		res, err := a.store.ReviseExploration(ctx, expID, db.ExplorationEdit{Expected: exp.Revision, Goal: in.Goal, Description: in.Description})
		if err != nil {
			return nil, err
		}
		a.applyExplorationEdit(res)
		return a.mainTaskStatus(res.Task), nil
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
		a.live.StartResumed(a.appCtx, exp)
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
		"revision": exp.Revision, "task_id": exp.ID, "status": exp.Status, "goal": exp.Goal, "description": exp.Description,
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

	res, err := a.store.ReviseExploration(ctx, exp.ID, db.ExplorationEdit{Expected: exp.Revision, Restart: true, Goal: in.Goal, Description: in.Description, Workers: in.MaxWorkers, Goals: in.Goals, Hints: in.Hints, Constraints: in.Constraints})
	if err != nil {
		return nil, err
	}
	a.applyExplorationEdit(res)
	out := a.mainTaskStatus(res.Task)
	out["restarted"] = exp.Status != "open" && exp.Status != "paused"
	out["goal_ids"] = res.Goals
	out["hint_ids"] = res.Hints
	out["constraint_ids"] = res.Constraints
	out["planner"] = "awakened"
	return out, nil
}

func (a *aegissAPI) applyExplorationEdit(result db.EditResult) {
	e := result.Task
	if a.live == nil {
		return
	}
	if result.Replaced || result.PreviousStatus != e.Status {
		_ = a.live.waitCancelledRuntime(context.Background(), e.ID, true)
		if e.Status == "open" {
			if a.beforeRuntimeStart != nil {
				a.beforeRuntimeStart()
			}
			if result.PreviousStatus == "achieved" && !result.Replaced {
				a.live.startRestarted(a.appCtx, &db.RestartResult{PreviousStatus: "achieved", Exploration: e}, true)
			} else {
				a.live.Start(a.appCtx, e)
			}
		}
	} else {
		a.live.mu.Lock()
		rt := a.live.runtimes[e.ID]
		a.live.mu.Unlock()
		if rt != nil {
			rt.slotsMu.Lock()
			rt.workerLimit = e.MaxWorkers
			rt.slotsMu.Unlock()
			a.live.wakeWorkers(rt)
		}
	}
	if e.Status == "open" {
		a.live.Wake(e.ID, agentrt.TriggerEvent{Kind: "hint", Detail: "Task updated. Check the current requirements."})
	}
	if a.broadcaster != nil {
		a.broadcaster.PublishStatus(expStreamKey(e.ID), StreamStatus{Status: e.Status})
		a.broadcaster.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: e.ID, Status: e.Status})
	}
}
