package agentrt

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Autumn-27/norma/agentcore"
	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

const (
	defaultOverviewBudgetChars = 12000
	defaultWakeOverviewChars   = 6000
)

// Norma adds these tools after assembly, so the same selection must apply here.
func configureSessionExtras(opts *agentcore.Options, selection db.SessionTools, role string, todos *actool.TodoStore, noa func() bool, root, session string) {
	if execution.SessionToolAllowed(selection, role, "TodoWrite") {
		if todos == nil {
			todos = actool.NewTodoStore()
		}
		opts.Todos = todos
	}
	if execution.SessionToolAllowed(selection, role, "Compress") {
		enableNoa(opts, noa, root, session, noaWarn(session))
	}
}

type graphStore interface {
	Root(ctx context.Context) (description, goal string, err error)
	OriginFactID(ctx context.Context) (int64, error)
	ListNodes(ctx context.Context) ([]*db.ExplorationNode, error)
	GetNode(ctx context.Context, id int64) (*db.ExplorationNode, error)
	ListEdges(ctx context.Context) ([]db.ExplorationEdge, error)
	ListConstraints(ctx context.Context) ([]db.TaskConstraint, error)
	CoveredMembers(ctx context.Context) (map[int64]int64, error)
	AddNode(ctx context.Context, kind string, payload map[string]any, priority int, state, origin string) (int64, error)
	Link(ctx context.Context, srcID, dstID int64, rel string) error
	ProveGoal(ctx context.Context, goalID int64, factIDs []int64, summary string) error
	RecordWorkerFact(ctx context.Context, intent int64, owner string, payload map[string]any) (int64, error)
	AddConstraint(ctx context.Context, mode, rule string) (int64, error)
	IntentSummary(ctx context.Context, intentID int64) (db.IntentSummary, error)
	IntentActivityPage(ctx context.Context, intentID, before int64, limit int) ([]db.Activity, error)
	SearchActivities(ctx context.Context, query string, excludeNodeID int64, limit int) ([]db.Activity, error)
}

// ToolSet exposes the exploration reasoning graph to Planner, Worker, and MainAgent.
type ToolSet struct {
	ts           graphStore
	worker       string
	ownerNode    int64
	GoalMet      bool
	Reason       string
	FactsWritten int
	IntentsAdded int

	killWork    func(intentID int64, reason string) error
	steerWork   func(intentID int64, msg string) error
	pauseTask   func(reason string) error
	saveHandoff func(ctx context.Context, h db.TaskHandoff) error
	notifyWake  func()
	requireOpen func(context.Context) error

	PausedForOperator bool
	PauseReason       string
}

func NewToolSet(ts graphStore, worker string) *ToolSet {
	return &ToolSet{ts: ts, worker: worker}
}

func (t *ToolSet) SetOwnerNode(id int64)                                         { t.ownerNode = id }
func (t *ToolSet) SetKillWork(fn func(int64, string) error)                      { t.killWork = fn }
func (t *ToolSet) SetSteerWork(fn func(int64, string) error)                     { t.steerWork = fn }
func (t *ToolSet) SetPauseTask(fn func(string) error)                            { t.pauseTask = fn }
func (t *ToolSet) SetSaveHandoff(fn func(context.Context, db.TaskHandoff) error) { t.saveHandoff = fn }
func (t *ToolSet) SetNotify(fn func())                                           { t.notifyWake = fn }
func (t *ToolSet) SetRequireOpen(fn func(context.Context) error) {
	t.requireOpen = fn
}

func (t *ToolSet) checkOpen(ctx context.Context) error {
	if t.requireOpen == nil {
		return nil
	}
	return t.requireOpen(ctx)
}

func (t *ToolSet) wake() {
	if t.notifyWake != nil {
		t.notifyWake()
	}
}

// PlannerTools returns the graph manipulation and observability tools for the Planner.
func (t *ToolSet) PlannerTools() []actool.CoreTool {
	tools := []actool.CoreTool{
		t.graphOverviewTool(),
		t.readGraphTool(),
		t.nodeDetailTool(),
		t.createGoalTool(),
		t.proveGoalTool(),
		t.createIntentTool(),
		t.addHintTool(),
		t.getWorkerOutputTool(),
		t.getWorkerTraceTool(),
		t.listWorkerTracesTool(),
		t.searchAllWorkerTracesTool(),
	}
	if t.killWork != nil {
		tools = append(tools, t.killWorkerTool())
	}
	if t.steerWork != nil {
		tools = append(tools, t.steerWorkerTool())
	}
	if t.pauseTask != nil {
		tools = append(tools, t.pauseForOperatorTool())
	}
	if t.saveHandoff != nil {
		tools = append(tools, t.saveContinuityStateTool())
	}
	return tools
}

// WorkerTools returns the graph read/write and cross-trace search tools for a Worker.
func (t *ToolSet) WorkerTools() []actool.CoreTool {
	return []actool.CoreTool{
		t.graphOverviewTool(),
		t.readGraphTool(),
		t.nodeDetailTool(),
		t.recordFactTool(),
		t.addHintTool(),
		t.searchAllWorkerTracesTool(),
	}
}

// MainAgentTools returns tools for inspecting and steering the exploration graph.
func (t *ToolSet) MainAgentTools() []actool.CoreTool {
	return []actool.CoreTool{
		t.graphOverviewTool(),
		t.readGraphTool(),
		t.nodeDetailTool(),
		t.createGoalTool(),
		t.addHintTool(),
		t.addConstraintTool(),
		t.listWorkerTracesTool(),
		t.getWorkerOutputTool(),
		t.getWorkerTraceTool(),
	}
}

func allowAll(_ context.Context, _ json.RawMessage, _ acperm.Context) acperm.Decision {
	return acperm.Allowed()
}

func objSchema(props map[string]any, req ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(req) > 0 {
		s["required"] = req
	}
	return s
}

func jsonText(v any) (actool.Result, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	return actool.Text(string(b)), nil
}

type overviewBudget struct {
	rem       int
	truncated bool
}

func (b *overviewBudget) take(s string, limit int) string {
	if b.rem <= 0 {
		b.truncated = true
		return ""
	}
	s = strings.TrimSpace(s)
	if limit > 0 {
		s = firstLine(s, limit)
	}
	if len(s) > b.rem {
		b.truncated = true
		r := []rune(s)
		if len(r) > b.rem {
			s = string(r[:max(0, b.rem)]) + "…"
		}
		b.rem = 0
		return s
	}
	b.rem -= len(s)
	return s
}

// BuildGraphOverview renders a token-budgeted overview of the exploration graph.
func BuildGraphOverview(ctx context.Context, ts graphStore, maxChars int) (string, error) {
	if ts == nil {
		return "", fmt.Errorf("exploration store unavailable")
	}
	if maxChars <= 0 {
		maxChars = defaultOverviewBudgetChars
	}
	nodes, err := ts.ListNodes(ctx)
	if err != nil {
		return "", err
	}
	edges, _ := ts.ListEdges(ctx)
	constraints, _ := ts.ListConstraints(ctx)
	covered, _ := ts.CoveredMembers(ctx)
	desc, goal, _ := ts.Root(ctx)

	b := &overviewBudget{rem: maxChars}
	var out strings.Builder
	fmt.Fprintf(&out, "Goal: %s\n", b.take(goal, 300))
	if strings.TrimSpace(desc) != "" {
		fmt.Fprintf(&out, "Description: %s\n", b.take(desc, 300))
	}
	if len(constraints) > 0 {
		out.WriteString("\nConstraints:\n")
		for _, c := range constraints {
			line := fmt.Sprintf("- [%s] %s", strings.ToUpper(c.Mode), b.take(c.Rule, 200))
			out.WriteString(line + "\n")
		}
	}

	var goals, intents, facts, hints, digests []*db.ExplorationNode
	for _, n := range nodes {
		if covered[n.ID] > 0 {
			continue
		}
		switch n.Kind {
		case db.NodeKindGoal:
			goals = append(goals, n)
		case db.NodeKindIntent:
			intents = append(intents, n)
		case db.NodeKindFact:
			facts = append(facts, n)
		case db.NodeKindHint:
			hints = append(hints, n)
		case db.NodeKindDigest:
			if n.State == db.StateDigestActive {
				digests = append(digests, n)
			}
		}
	}

	nodeSummary := func(n *db.ExplorationNode, limit int) string {
		var p map[string]any
		_ = json.Unmarshal(n.Payload, &p)
		s, _ := p["summary"].(string)
		if checks, ok := p["acceptance"]; ok {
			raw, _ := json.Marshal(checks)
			s = string(raw) + " " + s
			if p["pending_confirmation"] == true {
				s = "Awaiting operator confirmation. Do not resubmit. " + s
			}
			if p["confirmed"] == false {
				s = "Operator requested rework. Obtain fresh evidence. " + s
			}
		}
		return b.take(s, limit)
	}

	if len(goals) > 0 {
		out.WriteString("\nGoals:\n")
		for _, n := range goals {
			if b.rem <= 0 {
				b.truncated = true
				break
			}
			fmt.Fprintf(&out, "- goal#%d [%s]: %s\n", n.ID, n.State, nodeSummary(n, 220))
		}
	}
	if len(digests) > 0 {
		out.WriteString("\nDigests (compacted cold history):\n")
		for _, n := range digests {
			if b.rem <= 0 {
				b.truncated = true
				break
			}
			fmt.Fprintf(&out, "- digest#%d: %s\n", n.ID, nodeSummary(n, 320))
		}
	}
	if len(intents) > 0 {
		out.WriteString("\nIntents:\n")
		for _, n := range intents {
			if b.rem <= 0 {
				b.truncated = true
				break
			}
			extra := ""
			if n.Owner != "" {
				extra += " owner=" + n.Owner
			}
			if n.BlockedReason != "" {
				extra += " reason=" + b.take(n.BlockedReason, 120)
			}
			fmt.Fprintf(&out, "- intent#%d [%s p=%d%s]: %s\n", n.ID, n.State, n.Priority, extra, nodeSummary(n, 220))
		}
	}
	if len(facts) > 0 {
		out.WriteString("\nFacts:\n")
		for _, n := range facts {
			if b.rem <= 0 {
				b.truncated = true
				break
			}
			fmt.Fprintf(&out, "- fact#%d [%s]: %s\n", n.ID, n.State, nodeSummary(n, 240))
		}
	}
	if len(hints) > 0 {
		out.WriteString("\nHints:\n")
		for _, n := range hints {
			if b.rem <= 0 {
				b.truncated = true
				break
			}
			fmt.Fprintf(&out, "- hint#%d (%s): %s\n", n.ID, n.Origin, nodeSummary(n, 200))
		}
	}
	if len(edges) > 0 {
		fmt.Fprintf(&out, "\nCounts: nodes=%d edges=%d covered_cold=%d\n", len(nodes), len(edges), len(covered))
	}
	if b.truncated {
		out.WriteString("[overview truncated at budget; use node_detail(node_id) for full payload]\n")
	}
	return out.String(), nil
}

func (t *ToolSet) graphOverviewTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "graph_overview",
		Description: "Read a token-budgeted overview of goals, intents, facts, hints, digests, and constraints. Use node_detail to inspect full payload of any node.",
		Schema: objSchema(map[string]any{
			"max_chars": map[string]any{"type": "integer", "description": "Optional character budget (default 12000)"},
		}),
		ReadOnly:    func(json.RawMessage) bool { return true },
		Concurrent:  func(json.RawMessage) bool { return true },
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var args struct {
				MaxChars int `json:"max_chars"`
			}
			_ = json.Unmarshal(in, &args)
			txt, err := BuildGraphOverview(ctx, t.ts, args.MaxChars)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(txt), nil
		},
	})
}

func (t *ToolSet) readGraphTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "read_graph",
		Description: "Read current exploration goals, intents (with state), facts, hints, digests, and constraints (budgeted summary; use node_detail for full payloads).",
		Schema:      objSchema(map[string]any{}),
		ReadOnly:    func(json.RawMessage) bool { return true },
		Concurrent:  func(json.RawMessage) bool { return true },
		Permissions: allowAll,
		Run: func(ctx context.Context, _ json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("exploration store unavailable"), nil
			}
			nodes, err := t.ts.ListNodes(ctx)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			edges, _ := t.ts.ListEdges(ctx)
			constraints, _ := t.ts.ListConstraints(ctx)
			covered, _ := t.ts.CoveredMembers(ctx)
			desc, goal, _ := t.ts.Root(ctx)
			budget := &overviewBudget{rem: defaultOverviewBudgetChars}

			var goals, intents, facts, hints, digests []map[string]any
			for _, n := range nodes {
				if covered[n.ID] > 0 {
					continue
				}
				var p map[string]any
				_ = json.Unmarshal(n.Payload, &p)
				sum, _ := p["summary"].(string)
				item := map[string]any{
					"id": n.ID, "state": n.State, "summary": budget.take(sum, 300), "origin": n.Origin,
				}
				for _, key := range []string{"review_of", "review_goal_id", "review_result", "intent_id", "confidence"} {
					if value, ok := p[key]; ok {
						item[key] = value
					}
				}
				if evidence, ok := p["evidence"].(string); ok {
					item["evidence"] = budget.take(evidence, 300)
				}
				if det, ok := p["detail"].(string); ok && det != "" {
					item["detail"] = budget.take(det, 300)
				}
				if n.Owner != "" {
					item["owner"] = n.Owner
				}
				if n.BlockedReason != "" {
					item["blocked_reason"] = budget.take(n.BlockedReason, 200)
				}
				switch n.Kind {
				case db.NodeKindGoal:
					goals = append(goals, item)
				case db.NodeKindIntent:
					item["priority"] = n.Priority
					intents = append(intents, item)
				case db.NodeKindFact:
					facts = append(facts, item)
				case db.NodeKindHint:
					hints = append(hints, item)
				case db.NodeKindDigest:
					if n.State == db.StateDigestActive {
						item["member_ids"] = p["member_ids"]
						digests = append(digests, item)
					}
				}
			}
			return jsonText(map[string]any{
				"description": budget.take(desc, 400),
				"goal":        budget.take(goal, 400),
				"goals":       goals,
				"intents":     intents,
				"facts":       facts,
				"hints":       hints,
				"digests":     digests,
				"edge_count":  len(edges),
				"constraints": constraints,
				"truncated":   budget.truncated,
			})
		},
	})
}

func (t *ToolSet) nodeDetailTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "node_detail",
		Description: "Fetch the complete untruncated payload and connected edges of a single exploration node by node_id.",
		Schema: objSchema(map[string]any{
			"node_id": map[string]any{"type": "integer"},
		}, "node_id"),
		ReadOnly:    func(json.RawMessage) bool { return true },
		Concurrent:  func(json.RawMessage) bool { return true },
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("exploration store unavailable"), nil
			}
			var args struct {
				NodeID int64 `json:"node_id"`
			}
			if err := json.Unmarshal(in, &args); err != nil || args.NodeID <= 0 {
				return actool.Errorf("valid node_id required"), nil
			}
			n, err := t.ts.GetNode(ctx, args.NodeID)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if n == nil {
				return actool.Errorf(fmt.Sprintf("node #%d not found", args.NodeID)), nil
			}
			var payload any
			_ = json.Unmarshal(n.Payload, &payload)
			edges, _ := t.ts.ListEdges(ctx)
			var related []db.ExplorationEdge
			for _, e := range edges {
				if e.SrcID == n.ID || e.DstID == n.ID {
					related = append(related, e)
				}
			}
			return jsonText(map[string]any{
				"id":              n.ID,
				"kind":            n.Kind,
				"state":           n.State,
				"priority":        n.Priority,
				"origin":          n.Origin,
				"owner":           n.Owner,
				"blocked_reason":  n.BlockedReason,
				"content_version": n.ContentVersion,
				"payload":         payload,
				"edges":           related,
			})
		},
	})
}

func (t *ToolSet) createGoalTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "create_goal",
		Description: "Add one sub-goal to the exploration graph.",
		Schema: objSchema(map[string]any{
			"summary": map[string]any{"type": "string", "description": "Clear verifiable sub-goal"},
		}, "summary"),
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var args struct {
				Summary string `json:"summary"`
			}
			if err := json.Unmarshal(in, &args); err != nil || strings.TrimSpace(args.Summary) == "" {
				return actool.Errorf("summary is required"), nil
			}
			if err := t.checkOpen(ctx); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			id, err := t.ts.AddNode(ctx, db.NodeKindGoal, map[string]any{"summary": strings.TrimSpace(args.Summary)}, 0, db.StateGoalOpen, t.worker)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			t.GoalMet = false
			t.wake()
			return jsonText(map[string]any{"goal_id": id})
		},
	})
}

func (t *ToolSet) proveGoalTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "prove_goal",
		Description: "Cite observed facts with evidence from completed intents. After review cite both the original fact and the latest passing review fact.",
		Schema: objSchema(map[string]any{
			"goal_id":  map[string]any{"type": "integer"},
			"fact_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
			"summary":  map[string]any{"type": "string", "description": "Concise, plain-language summary of the final verified outcome and decision-useful data (omit process logs, raw technical jargon, and internal IDs)"},
		}, "goal_id", "fact_ids", "summary"),
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
			var args struct {
				GoalID  int64   `json:"goal_id"`
				FactIDs []int64 `json:"fact_ids"`
				Summary string  `json:"summary"`
			}
			if err := json.Unmarshal(in, &args); err != nil || args.GoalID <= 0 || len(args.FactIDs) == 0 {
				return actool.Errorf("goal_id and non-empty fact_ids required"), nil
			}
			if strings.TrimSpace(args.Summary) == "" {
				return actool.Errorf("explain how the facts prove this goal"), nil
			}
			ids := make(map[int64]bool)
			for _, id := range args.FactIDs {
				ids[id] = true
			}
			reject := func(err error) (actool.Result, error) {
				gap := db.AsProofGap(err)
				if gap == nil {
					return actool.Errorf(err.Error()), nil
				}
				if es, ok := t.ts.(*db.ExplorationStore); ok {
					call := ""
					if tc != nil {
						call = tc.ToolUseID
					}
					recorded, e := es.RecordProofGap(ctx, args.GoalID, call, *gap)
					if e != nil {
						return actool.Errorf(fmt.Sprintf("proof check failed (%s), saving diagnostic: %s", err, e)), nil
					}
					return actool.Errorf(recorded.JSON()), nil
				}
				return actool.Errorf(gap.JSON()), nil
			}
			if err := t.ts.ProveGoal(ctx, args.GoalID, args.FactIDs, strings.TrimSpace(args.Summary)); err != nil {
				return reject(err)
			}
			clear := func() {
				if es, ok := t.ts.(*db.ExplorationStore); ok {
					_ = es.ClearProofGaps(ctx, args.GoalID)
				}
			}
			if n, e := t.ts.GetNode(ctx, args.GoalID); e == nil && n != nil && n.State == db.StateGoalOpen {
				clear()
				return jsonText(map[string]any{"goal_id": args.GoalID, "state": "awaiting_user_confirmation", "all_goals_met": false})
			}
			var err error
			t.GoalMet, err = allGoalsProved(ctx, t.ts)
			if err != nil {
				return reject(err)
			}
			clear()
			if t.GoalMet {
				t.Reason = strings.TrimSpace(args.Summary)
			}
			return jsonText(map[string]any{"goal_id": args.GoalID, "state": db.StateGoalMet, "proved_by": len(ids), "all_goals_met": t.GoalMet})
		},
	})
}

func (t *ToolSet) createIntentTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "create_intent",
		Description: "Dispatch a concrete exploration intent for a worker agent to execute.",
		Schema: objSchema(map[string]any{
			"summary":   map[string]any{"type": "string", "description": "Actionable work instruction"},
			"detail":    map[string]any{"type": "string", "description": "Optional context, constraints, or inputs"},
			"priority":  map[string]any{"type": "integer", "description": "Higher priority runs first"},
			"parent_id": map[string]any{"type": "integer", "description": "Parent goal/fact/intent node id. Use the goal ID for a review."},
			"review_of": map[string]any{"type": "integer", "description": "For independent review, the original fact ID from completed work. Requires parent_id of the open goal."},
		}, "summary"),
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var args struct {
				Summary  string `json:"summary"`
				Detail   string `json:"detail"`
				Priority int    `json:"priority"`
				ParentID int64  `json:"parent_id"`
				ReviewOf int64  `json:"review_of"`
			}
			if err := json.Unmarshal(in, &args); err != nil || strings.TrimSpace(args.Summary) == "" {
				return actool.Errorf("summary is required"), nil
			}
			payload := map[string]any{"summary": strings.TrimSpace(args.Summary)}
			if strings.TrimSpace(args.Detail) != "" {
				payload["detail"] = strings.TrimSpace(args.Detail)
			}
			if tc := TaskClockFrom(ctx); tc.Final || t.GoalMet {
				return actool.Errorf("cannot dispatch after settlement"), nil
			}
			if es, ok := t.ts.(*db.ExplorationStore); ok {
				blocked, _, err := es.ProofWait(ctx, args.ParentID)
				if err != nil {
					return actool.Errorf("proof state unavailable: " + err.Error()), nil
				}
				if blocked {
					return actool.Errorf("proof_stalled: do not repeat this work. Supply parent_id of an independent open goal or end this round and wait for operator input"), nil
				}
			}
			if args.ReviewOf != 0 {
				payload["review_of"] = args.ReviewOf
				payload["review_goal_id"] = args.ParentID
			}
			id, err := t.ts.AddNode(ctx, db.NodeKindIntent, payload, args.Priority, db.StateIntentOpen, t.worker)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if args.ReviewOf == 0 {
				parent := args.ParentID
				if parent <= 0 {
					parent, _ = t.ts.OriginFactID(ctx)
				}
				if parent > 0 {
					_ = t.ts.Link(ctx, parent, id, db.RelSpawns)
				}
			}
			t.IntentsAdded++
			return jsonText(map[string]any{"intent_id": id, "state": db.StateIntentOpen})
		},
	})
}

func (t *ToolSet) recordFactTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "record_fact",
		Description: "Record an observation with concrete evidence (command and output, artifact, or source) or label an inference. When extending a referenced report, first call domain_library(source_task=ID) yourself, then provide delivery with the updated root filename. For an independent review include review_result.",
		Schema: objSchema(map[string]any{
			"summary":       map[string]any{"type": "string"},
			"detail":        map[string]any{"type": "string"},
			"evidence":      map[string]any{"type": "string"},
			"receipt_ids":   map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "maxItems": 32, "description": "Cite successful system receipt IDs from this attempt."},
			"delivery":      map[string]any{"type": "string", "description": "Updated report filename in the task root (.md/.txt)."},
			"review_result": map[string]any{"type": "string", "enum": []string{"passed", "failed", "blocked"}},
			"confidence":    map[string]any{"type": "string", "enum": []string{"observed", "inferred"}},
			"intent_id":     map[string]any{"type": "integer"},
		}, "summary"),
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var args struct {
				Summary      string  `json:"summary"`
				Detail       string  `json:"detail"`
				Evidence     string  `json:"evidence"`
				Delivery     string  `json:"delivery"`
				ReceiptIDs   []int64 `json:"receipt_ids"`
				ReviewResult string  `json:"review_result"`
				Confidence   string  `json:"confidence"`
				IntentID     int64   `json:"intent_id"`
			}
			if err := json.Unmarshal(in, &args); err != nil || strings.TrimSpace(args.Summary) == "" {
				return actool.Errorf("summary is required"), nil
			}
			conf := args.Confidence
			if conf == "" {
				conf = "observed"
			}
			payload := map[string]any{
				"summary":    strings.TrimSpace(args.Summary),
				"detail":     args.Detail,
				"evidence":   args.Evidence,
				"confidence": conf,
			}
			if t.ownerNode <= 0 || (args.IntentID != 0 && args.IntentID != t.ownerNode) {
				return actool.Errorf("facts must belong to your assigned intent"), nil
			}
			if conf != "observed" && conf != "inferred" {
				return actool.Errorf("invalid confidence"), nil
			}
			if conf == "observed" && strings.TrimSpace(args.Evidence) == "" {
				return actool.Errorf("provide concrete evidence for an observation"), nil
			}
			intent, err := t.ts.GetNode(ctx, t.ownerNode)
			if err != nil || intent == nil || intent.Kind != db.NodeKindIntent {
				return actool.Errorf("missing assigned intent"), nil
			}
			var spec db.EvidenceFields
			if json.Unmarshal(intent.Payload, &spec) != nil {
				return actool.Errorf("invalid intent"), nil
			}
			if args.ReviewResult != "" {
				if spec.ReviewOf == 0 || conf != "observed" || (args.ReviewResult != "passed" && args.ReviewResult != "failed" && args.ReviewResult != "blocked") {
					return actool.Errorf("only a review intent may report an observed review result"), nil
				}
				payload["review_result"] = args.ReviewResult
				payload["review_of"] = spec.ReviewOf
			}
			if len(args.ReceiptIDs) > 0 {
				payload["receipt_ids"] = args.ReceiptIDs
			}
			if args.Delivery != "" {
				payload["delivery"] = args.Delivery
			}
			payload["intent_id"] = t.ownerNode
			id, err := t.ts.RecordWorkerFact(ctx, t.ownerNode, t.worker, payload)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			// Ordinary observations are picked up on completion or heartbeat.
			// Use add_hint to signal a decision that cannot wait for settlement.
			t.FactsWritten++
			return jsonText(map[string]any{"fact_id": id})
		},
	})
}

func (t *ToolSet) addHintTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "add_hint",
		Description: "Add a strategic hint to guide planner/worker decisions.",
		Schema: objSchema(map[string]any{
			"summary": map[string]any{"type": "string"},
		}, "summary"),
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var args struct {
				Summary string `json:"summary"`
			}
			if err := json.Unmarshal(in, &args); err != nil || strings.TrimSpace(args.Summary) == "" {
				return actool.Errorf("summary is required"), nil
			}
			if err := t.checkOpen(ctx); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			id, err := t.ts.AddNode(ctx, db.NodeKindHint, map[string]any{"summary": strings.TrimSpace(args.Summary)}, 0, "active", t.worker)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			t.wake()
			return jsonText(map[string]any{"hint_id": id})
		},
	})
}

func (t *ToolSet) addConstraintTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "add_constraint",
		Description: "Add an operational allow/deny constraint rule to the exploration.",
		Schema: objSchema(map[string]any{
			"mode": map[string]any{"type": "string", "enum": []string{"allow", "deny"}},
			"rule": map[string]any{"type": "string"},
		}, "mode", "rule"),
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var args struct {
				Mode string `json:"mode"`
				Rule string `json:"rule"`
			}
			if err := json.Unmarshal(in, &args); err != nil || strings.TrimSpace(args.Rule) == "" {
				return actool.Errorf("mode and rule required"), nil
			}
			if err := t.checkOpen(ctx); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			id, err := t.ts.AddConstraint(ctx, args.Mode, strings.TrimSpace(args.Rule))
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			t.wake()
			return jsonText(map[string]any{"constraint_id": id})
		},
	})
}

func (t *ToolSet) getWorkerOutputTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "get_worker_output",
		Description: "Read the final summary, state, blocked reason, and yielded facts of a worker intent.",
		Schema: objSchema(map[string]any{
			"intent_id": map[string]any{"type": "integer"},
		}, "intent_id"),
		ReadOnly:    func(json.RawMessage) bool { return true },
		Concurrent:  func(json.RawMessage) bool { return true },
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("exploration store unavailable"), nil
			}
			var args struct {
				IntentID int64 `json:"intent_id"`
			}
			if err := json.Unmarshal(in, &args); err != nil || args.IntentID <= 0 {
				return actool.Errorf("valid intent_id required"), nil
			}
			n, err := t.ts.GetNode(ctx, args.IntentID)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if n == nil {
				return actool.Errorf(fmt.Sprintf("intent #%d not found", args.IntentID)), nil
			}
			status, err := t.ts.IntentSummary(ctx, args.IntentID)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			edges, _ := t.ts.ListEdges(ctx)
			var factIDs []int64
			for _, e := range edges {
				if e.SrcID == args.IntentID && e.Rel == db.RelYields {
					factIDs = append(factIDs, e.DstID)
				}
			}
			return jsonText(map[string]any{
				"intent_id":      n.ID,
				"state":          n.State,
				"owner":          n.Owner,
				"blocked_reason": n.BlockedReason,
				"yielded_facts":  factIDs,
				"output":         status.Output,
				"last_error":     firstLine(status.LastError, 240),
				"activity_count": status.Count,
			})
		},
	})
}

func (t *ToolSet) getWorkerTraceTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "get_worker_trace",
		Description: "Newest steps of a worker in chronological order. Use next_before as before to page backwards.",
		Schema: objSchema(map[string]any{
			"intent_id": map[string]any{"type": "integer"},
			"limit":     map[string]any{"type": "integer", "description": "Max steps to return (default 40, maximum 200)"},
			"before":    map[string]any{"type": "integer", "description": "Exclusive activity ID"},
		}, "intent_id"),
		ReadOnly:    func(json.RawMessage) bool { return true },
		Concurrent:  func(json.RawMessage) bool { return true },
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("exploration store unavailable"), nil
			}
			var args struct {
				IntentID int64 `json:"intent_id"`
				Limit    int   `json:"limit"`
				Before   int64 `json:"before"`
			}
			if err := json.Unmarshal(in, &args); err != nil || args.IntentID <= 0 {
				return actool.Errorf("valid intent_id required"), nil
			}
			if args.Limit <= 0 {
				args.Limit = 40
			}
			if args.Before < 0 {
				return actool.Errorf("invalid cursor"), nil
			}
			args.Limit = min(args.Limit, 200)
			acts, err := t.ts.IntentActivityPage(ctx, args.IntentID, args.Before, args.Limit)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			steps := make([]map[string]any, 0, len(acts))
			for _, a := range acts {
				steps = append(steps, map[string]any{
					"id":       a.ID,
					"kind":     a.Kind,
					"tool":     a.Tool,
					"is_error": a.IsError,
					"summary":  firstLine(a.Summary, 240),
				})
			}
			out := map[string]any{"intent_id": args.IntentID, "steps": steps}
			if len(acts) == args.Limit {
				out["next_before"] = acts[0].ID
			}
			return jsonText(out)
		},
	})
}

func (t *ToolSet) listWorkerTracesTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "list_worker_traces",
		Description: "List all worker intents with their state, owner, and latest activity summary.",
		Schema:      objSchema(map[string]any{}),
		ReadOnly:    func(json.RawMessage) bool { return true },
		Concurrent:  func(json.RawMessage) bool { return true },
		Permissions: allowAll,
		Run: func(ctx context.Context, _ json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("exploration store unavailable"), nil
			}
			nodes, err := t.ts.ListNodes(ctx)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			var traces []map[string]any
			for _, n := range nodes {
				if n.Kind != db.NodeKindIntent {
					continue
				}
				var p map[string]any
				_ = json.Unmarshal(n.Payload, &p)
				sum, _ := p["summary"].(string)
				status, err := t.ts.IntentSummary(ctx, n.ID)
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				traces = append(traces, map[string]any{
					"intent_id":     n.ID,
					"state":         n.State,
					"owner":         n.Owner,
					"summary":       firstLine(sum, 160),
					"steps":         status.Count,
					"last_activity": firstLine(status.Latest, 160),
					"last_error":    firstLine(status.LastError, 240),
				})
			}
			return jsonText(map[string]any{"traces": traces})
		},
	})
}

func (t *ToolSet) searchAllWorkerTracesTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "search_all_worker_traces",
		Description: "Search only this task's worker activities by continuous substring, excluding your own intent. For explicitly referenced prior reports use domain_library with source_task.",
		Schema: objSchema(map[string]any{
			"query": map[string]any{"type": "string"},
			"limit": map[string]any{"type": "integer"},
		}, "query"),
		ReadOnly:    func(json.RawMessage) bool { return true },
		Concurrent:  func(json.RawMessage) bool { return true },
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("exploration store unavailable"), nil
			}
			var args struct {
				Query string `json:"query"`
				Limit int    `json:"limit"`
			}
			if err := json.Unmarshal(in, &args); err != nil || strings.TrimSpace(args.Query) == "" {
				return actool.Errorf("query is required"), nil
			}
			acts, err := t.ts.SearchActivities(ctx, args.Query, t.ownerNode, args.Limit)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			matches := make([]map[string]any, 0, len(acts))
			for _, a := range acts {
				matches = append(matches, map[string]any{
					"id":       a.ID,
					"node_id":  a.NodeID,
					"worker":   a.Worker,
					"kind":     a.Kind,
					"tool":     a.Tool,
					"is_error": a.IsError,
					"summary":  firstLine(a.Summary, 240),
				})
			}
			return jsonText(map[string]any{"matches": matches})
		},
	})
}

func (t *ToolSet) killWorkerTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "kill_worker",
		Description: "Terminate an active worker running the specified intent_id.",
		Schema: objSchema(map[string]any{
			"intent_id": map[string]any{"type": "integer"},
			"reason":    map[string]any{"type": "string", "description": "Optional audit category", "enum": []string{"duplicate", "capacity", "operator_request", "other"}},
		}, "intent_id"),
		Permissions: allowAll,
		Run: func(_ context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var args struct {
				IntentID int64  `json:"intent_id"`
				Reason   string `json:"reason"`
			}
			if err := json.Unmarshal(in, &args); err != nil || args.IntentID <= 0 {
				return actool.Errorf("valid intent_id required"), nil
			}
			switch args.Reason {
			case "duplicate", "capacity", "operator_request", "other":
			default:
				args.Reason = ""
			}
			if err := t.killWork(args.IntentID, args.Reason); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonText(map[string]any{"killed": args.IntentID})
		},
	})
}

func (t *ToolSet) steerWorkerTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "steer_worker",
		Description: "Send a course-correction message to a running worker before its next tool call.",
		Schema: objSchema(map[string]any{
			"intent_id": map[string]any{"type": "integer"},
			"message":   map[string]any{"type": "string"},
		}, "intent_id", "message"),
		Permissions: allowAll,
		Run: func(_ context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var args struct {
				IntentID int64  `json:"intent_id"`
				Message  string `json:"message"`
			}
			if err := json.Unmarshal(in, &args); err != nil || args.IntentID <= 0 || strings.TrimSpace(args.Message) == "" {
				return actool.Errorf("valid intent_id and message required"), nil
			}
			if err := t.steerWork(args.IntentID, strings.TrimSpace(args.Message)); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonText(map[string]any{"steered": args.IntentID})
		},
	})
}

func (t *ToolSet) pauseForOperatorTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "pause_for_operator",
		Description: "Pause the task and hand control to the operator when external blockers prevent further progress (e.g. repeated HTTP 403/429 WAF checkpoints, missing credentials, or required source adjustments). Stops idle heartbeat retries.",
		Schema: objSchema(map[string]any{
			"reason": map[string]any{"type": "string", "description": "Clear summary of the blocker and recommended operator action."},
		}, "reason"),
		Permissions: allowAll,
		Run: func(_ context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var args struct {
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal(in, &args); err != nil || strings.TrimSpace(args.Reason) == "" {
				return actool.Errorf("non-empty reason is required"), nil
			}
			reason := strings.TrimSpace(args.Reason)
			if err := t.pauseTask(reason); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			t.PausedForOperator = true
			t.PauseReason = reason
			return jsonText(map[string]any{"paused": true, "reason": reason})
		},
	})
}

func (t *ToolSet) saveContinuityStateTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "save_continuity_state",
		Description: "Save structured continuity handoff state for future runs of this task (whether product tracking, arbitrage pursuit, ongoing pentesting, or any long-running objective). Record cumulative progress, optional persistent_state JSON (ledger, discovered endpoints, tested hypotheses, open positions, etc.), next_actions for the next run, and goal_fulfilled=true ONLY when the long-term objective is permanently complete so continuous auto-follow-up should stop.",
		Schema: objSchema(map[string]any{
			"progress_summary": map[string]any{"type": "string", "description": "Cumulative progress and this run's key findings (1-4000 chars)."},
			"persistent_state": map[string]any{"type": "object", "description": "Optional structured JSON state ledger (<= 16 KiB) carried forward to the next run."},
			"next_actions":     map[string]any{"type": "string", "description": "Concrete priority items for the next run to follow up (<= 4000 chars)."},
			"goal_fulfilled":   map[string]any{"type": "boolean", "description": "Set true ONLY when the overarching long-term objective is fully and permanently satisfied."},
		}, "progress_summary"),
		Permissions: allowAll,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if err := t.checkOpen(ctx); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			var args struct {
				ProgressSummary string          `json:"progress_summary"`
				PersistentState json.RawMessage `json:"persistent_state"`
				NextActions     string          `json:"next_actions"`
				GoalFulfilled   bool            `json:"goal_fulfilled"`
			}
			if err := json.Unmarshal(in, &args); err != nil || strings.TrimSpace(args.ProgressSummary) == "" {
				return actool.Errorf("non-empty progress_summary is required"), nil
			}
			h := db.TaskHandoff{
				ProgressSummary: args.ProgressSummary,
				PersistentState: args.PersistentState,
				NextActions:     args.NextActions,
				GoalFulfilled:   args.GoalFulfilled,
			}
			if err := t.saveHandoff(ctx, h); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonText(map[string]any{"saved": true, "goal_fulfilled": h.GoalFulfilled})
		},
	})
}

func loadEvidence(ctx context.Context, ts graphStore) (*db.EvidenceGraph, error) {
	nodes, err := ts.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	edges, err := ts.ListEdges(ctx)
	if err != nil {
		return nil, err
	}
	return db.IndexEvidence(nodes, edges), nil
}

func allGoalsProved(ctx context.Context, ts graphStore) (bool, error) {
	g, err := loadEvidence(ctx, ts)
	if err != nil || !g.Complete() {
		return false, err
	}
	if es, ok := ts.(*db.ExplorationStore); ok {
		return es.ReportsCurrent(ctx)
	}
	return true, nil
}
