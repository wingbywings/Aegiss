package agentrt

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/sandbox"
)

const goalsDefaultPrompt = `You decompose a user task into clear, concrete, verifiable sub-goals and operational constraints.
1. Extract any explicit operational boundaries (allow/deny) via set_constraints. Do not invent rules not present in the request.
2. Call set_goals with 1 to 6 final deliverable sub-goals (outcomes, not intermediate investigation steps).`

type GoalSpec struct {
	Summary string `json:"summary"`
}

type ConstraintSpec struct {
	Mode string `json:"mode"`
	Rule string `json:"rule"`
}

// GoalTools provides the built-in tools for the initial decomposition pass.
func GoalTools(ts *db.ExplorationStore, submittedGoals *[]GoalSpec) []actool.CoreTool {
	setConstraints := actool.Build(actool.Spec{
		Name:        "set_constraints",
		Description: "Register explicit allow/deny operational constraints from the task goal.",
		Schema: objSchema(map[string]any{
			"constraints": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"mode": map[string]any{"type": "string", "enum": []string{"allow", "deny"}},
						"rule": map[string]any{"type": "string"},
					},
					"required": []string{"mode", "rule"},
				},
			},
		}, "constraints"),
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var args struct {
				Constraints []ConstraintSpec `json:"constraints"`
			}
			if err := json.Unmarshal(in, &args); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			for _, c := range args.Constraints {
				if strings.TrimSpace(c.Rule) != "" {
					_, _ = ts.AddConstraint(ctx, c.Mode, strings.TrimSpace(c.Rule))
				}
			}
			return actool.Text(fmt.Sprintf("registered %d constraints", len(args.Constraints))), nil
		},
	})

	setGoals := actool.Build(actool.Spec{
		Name:        "set_goals",
		Description: "Submit decomposed verifiable sub-goals.",
		Schema: objSchema(map[string]any{
			"goals": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"summary": map[string]any{"type": "string"},
					},
					"required": []string{"summary"},
				},
			},
		}, "goals"),
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var args struct {
				Goals []GoalSpec `json:"goals"`
			}
			if err := json.Unmarshal(in, &args); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			for _, g := range args.Goals {
				if strings.TrimSpace(g.Summary) != "" {
					*submittedGoals = append(*submittedGoals, g)
					_, _ = ts.AddNode(ctx, db.NodeKindGoal, map[string]any{"summary": strings.TrimSpace(g.Summary)}, 0, db.StateGoalOpen, "goals")
				}
			}
			return actool.Text(fmt.Sprintf("created %d goals", len(args.Goals))), nil
		},
	})

	return []actool.CoreTool{setConstraints, setGoals}
}

// DecomposeGoals extracts constraints and initial sub-goals into ts.
func DecomposeGoals(ctx context.Context, prov llm.Provider, description, goal string, ts *db.ExplorationStore, selection db.SessionTools, cfg execution.AssemblyConfig, hooks harness.HookRunner) error {
	return DecomposeGoalsWithLocale(ctx, prov, description, goal, "", ts, selection, cfg, hooks)
}

// DecomposeGoalsWithLocale extracts constraints and initial sub-goals into ts
// while applying output language guidance for locale.
func DecomposeGoalsWithLocale(ctx context.Context, prov llm.Provider, description, goal, locale string, ts *db.ExplorationStore, selection db.SessionTools, cfg execution.AssemblyConfig, hooks harness.HookRunner) error {
	if prov == nil || ts == nil {
		return nil
	}
	var submittedGoals []GoalSpec
	tools := GoalTools(ts, &submittedGoals)
	tools = slices.DeleteFunc(tools, func(t actool.CoreTool) bool { return !selection.Allows(t.Name()) })
	prompt := goalsDefaultPrompt
	if selection != nil {
		prompt += "\nOnly perform the steps with tools available in this session."
	}
	prompt += "\n\n" + OutputLanguageGuidance(locale, "goals")
	system := []string{prompt}
	if len(tools) > 0 {
		cfg.AgentRole = "goals"
		cfg.ExtraTools = tools
		cfg.WorkDir = filepath.Join(cfg.DataDir, "explorations", fmt.Sprint(cfg.TaskID))
		if sb := cfg.Sandbox; sb != nil && sb.Enabled() {
			target := sandbox.Target{Scope: sandbox.ScopeTask, OwnerID: fmt.Sprint(cfg.TaskID)}
			sb.Acquire(target)
			defer sb.Release(target)
			ctx = sandbox.WithTarget(ctx, target)
			cfg.WorkDir = sb.Config().LocalRootFor(target)
		}
		if err := os.MkdirAll(cfg.WorkDir, 0755); err != nil {
			return err
		}
		assembled, err := execution.AssembleSessionTools(ctx, cfg)
		if err != nil {
			return err
		}
		defer assembled.Cleanup()
		prov = assembled.GuardProvider(prov)
		tools = assembled.Tools
		system, _ = execution.DeferredSystem(prompt, assembled.Deferred)
	}
	opts := agentcore.Options{
		Hooks:                  hooks,
		Provider:               prov,
		SystemPrompt:           system,
		Tools:                  tools,
		PermissionMode:         acperm.ModeBypass,
		MaxTurns:               4,
		DisableBackgroundTasks: true,
	}
	input := fmt.Sprintf("Task description: %s\nTask goal: %s", description, goal)
	var err error
	if len(tools) > 0 {
		_, _, err = CaptureRun(ctx, opts, input, nil)
	}
	if len(submittedGoals) == 0 && strings.TrimSpace(goal) != "" {
		_, _ = ts.AddNode(ctx, db.NodeKindGoal, map[string]any{"summary": strings.TrimSpace(goal)}, 0, db.StateGoalOpen, "goals")
	}
	return err
}
