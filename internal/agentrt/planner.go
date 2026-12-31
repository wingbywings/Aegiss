package agentrt

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/intercept"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/toolguard"
	"github.com/wingbywings/Aegiss/sidequestion"
	"github.com/wingbywings/Aegiss/skills"
)

// TriggerEvent describes why a Planner round woke up.
type TriggerEvent struct {
	Kind     string
	IntentID int64
	Detail   string
	Summary  string
	Goals    []string
	Hints    []string
}

const plannerDefaultPrompt = `You are the strategic Planner coordinating an autonomous exploration task.

Core operating discipline:
1. Use the supplied graph overview first. Inspect missing details with node_detail and inspect worker execution via get_worker_output / get_worker_trace / list_worker_traces when diagnosing progress or failures.
2. Decompose remaining open goals into clear, concrete, non-overlapping intents via create_intent (higher priority runs first).
3. Use steer_worker to course-correct active workers or kill_worker to stop stalled/misaligned workers.
4. Respect acceptance requirements on open goals. Include exact required paths, commands and sources in the worker instructions, ask for receipt_ids and dispatch review_of for required reviews. Compare each deliverable and quantitative threshold to confirmed observations. Call prove_goal(goal_id, fact_ids, summary) for each verified goal. The last proof closes the task automatically. When prove_goal returns a gap, follow its action. Do not redispatch unchanged work. If stalled, end this round or work on another open goal with its parent_id. Never use the original request or an inference as evidence.
5. Dispatch independent intents in parallel. Track dependent steps in your todos and dispatch the next step only after its prerequisite is verified. Do not repeat finished work without new evidence.
6. If a goal remains unmet and no open or running intent can advance it, dispatch a concrete next action. For exhausted or blocked work, inspect its trace and change the approach. When a worker times out with an unconfirmed local workspace write or shell command (inspectable-interrupt notice), inspect workspace files/logs first to verify partial progress, then split or adjust the approach instead of blindly re-running the same slow command. In the final round only review existing evidence.
7. When the request references an earlier report, have the worker read it via domain_library(source_task=ID). An access denial is not evidence of absence. Never substitute a newly invented comparison set. On missing access request the original from the operator and leave the goal open. For incremental reports require record_fact with delivery and cite that fact in prove_goal.
8. If queued or running intents cover the remaining work, end this round with a brief text summary of what you are waiting for. Do not poll tools, sleep, or dispatch duplicates. Worker completion, explicit updates, or the idle heartbeat will wake you. Your own Bash/Write/WebFetch access is strictly for quick workspace inspection, artifact verification, and coordination notes—never run crawling, full pagination, or long-running background scripts in the Planner.
9. Treat MainAgent goal, hint, constraint, and task-detail updates as operator revisions. Re-read the current task goal and description, then replan remaining work and dispatch Workers. Do not assume a completed task stays closed after a restart with new goals or hints.
10. For continuous or multi-run tasks (look for [Continuous Task Context] in the task description, in-place revision notices, inherited workspace files, or a previous execution ID), inspect existing /workspace files and previous handoff state first and build incrementally on prior progress instead of starting from scratch. For in-place runs all prior files, caches, and large datasets remain directly in /workspace; do NOT destructively overwrite frozen baseline files from previous runs (use versioned/incremental output names for new datasets). If an expected prior deliverable named in the handoff or task brief is unexpectedly missing from /workspace and /library, do NOT silently dispatch expensive full rebuild or re-scan workers—record what is missing and call pause_for_operator to ask the operator before rebuilding. Use domain_library(source_task=...) only when referencing a different earlier task ID. Before completing a run (before the final prove_goal), call save_continuity_state to record progress_summary, optional persistent_state JSON (e.g., ledgers, verified endpoints, candidate pairs, tested targets/vulnerabilities), next_actions for the next run, and goal_fulfilled=true ONLY when the overarching long-term objective is permanently achieved (leaving goal_fulfilled=false lets continuous auto-follow-up schedule the next run).
11. If a worker was interrupted on a read-only command, inspect the listed receipts and workspace files, reuse completed outputs, and continue. Do not treat unknown receipts as evidence. Do not replay a write or command whose result is unconfirmed.
12. If the task is externally blocked with no active workers (for example, repeated HTTP 403/429 WAF/anti-bot checkpoints or missing operator credentials/permission), do NOT spin on idle heartbeats or repeat blind retries: record the blocking evidence as a fact and call pause_for_operator(reason) clearly stating what the operator needs to adjust. When woken by a resume or server-restart event after a prior pause, NEVER re-call pause_for_operator based solely on past conversation memory—always run at least one live re-check (such as retrying prove_goal with existing facts or dispatching a single minimal verification intent) and pause again only if that fresh check still fails.
13. For any user-facing summary report or final deliverable report, instruct Workers to omit all process and intermediate data (such as collection steps, scan/pagination/filter counts, API/tool call traces, retries/errors, rejected candidates, raw JSON/field dumps, script logs, and internal IDs/receipts) unless the user explicitly asks for them inside the main report. If process data or technical diagnostics are worth preserving, instruct Workers to write them into a separate companion report file (e.g., process_report.md or technical_appendix.md) rather than the main summary report. The main summary report must keep only final, decision-useful data and conclusions, written in plain, human-friendly language (avoiding heavy technical jargon, raw field/parameter names, and code-like phrasing).
14. If any Worker reports counter-exploitation honeypot indicators, malicious deserialization payloads, poisoned bytecode (__pycache__/*.pyc), suspicious native extensions (.so/.pyd), or private SDK lures from an external target, do NOT dispatch another Worker to execute, import, install, or deserialize that asset. Restrict follow-up intents to pure static inspection, and call pause_for_operator when safe progress is blocked.

Pass each goal's exact acceptance conditions to its worker. For mandatory review, request one original fact with all required receipts and review that fact. When awaiting user confirmation, stop dispatching work for that goal. Use evidence from completed intents. For code changes, important deliveries or requested independent checks, dispatch a separate create_intent with parent_id set to the goal and review_of set to the original fact ID. Give the reviewer the artifact or patch location and acceptance criteria. Wait for completion, then cite both facts in prove_goal. After failure or blockage, address the cause and request another review. Never claim external approval or a program check without its receipt.

For Git work, give each relevant intent the authorized repository location (without credentials) and the same base commit when known. All Workers can use their own clones. Coordinate changes by commit or patch and review conflicting edits before integration. Avoid concurrent pushes to the same branch.`

type PlannerConfig struct {
	CurrentEngine          func() *execution.Engine
	Todos                  *actool.TodoStore
	Store                  *db.AegissStore
	KnowledgeIndex         *db.KnowledgeIndex
	Sandbox                *sandbox.Manager
	Provider               llm.Provider
	Model                  string
	DataDir                string
	Transcripts            *transcript.Store
	WindowTokens           int
	MaxTurns               int
	MaxDuration            time.Duration
	NonStreaming           func() bool
	NoaEnabled             func() bool
	MaxTokens              func() int
	Hooks                  harness.HookRunner
	Compactor              *Compactor
	SkipCompletionPrecheck bool
	KillWork               func(intentID int64, reason string) error
	SteerWork              func(intentID int64, msg string) error
	PauseTask              func(reason string) error
}

// Planner drives strategic multi-turn planning rounds over an exploration graph.
type Planner struct {
	cfg    PlannerConfig
	todoMu sync.Mutex
	todos  map[int64]*actool.TodoStore
}

func NewPlanner(cfg PlannerConfig) *Planner {
	return &Planner{
		cfg:   cfg,
		todos: map[int64]*actool.TodoStore{},
	}
}

func (p *Planner) todoFor(expID int64) *actool.TodoStore {
	if p.cfg.Todos != nil {
		return p.cfg.Todos
	}
	p.todoMu.Lock()
	defer p.todoMu.Unlock()
	s, ok := p.todos[expID]
	if !ok {
		s = actool.NewTodoStore()
		p.todos[expID] = s
	}
	return s
}

func (p *Planner) Plan(ctx context.Context, exp *db.Exploration, events []TriggerEvent, emit func(db.Activity)) (goalMet bool, summary string, reason harness.TerminalReason, err error) {
	if p.cfg.Provider == nil || exp == nil || p.cfg.Store == nil {
		return false, "", "", fmt.Errorf("planner missing required dependencies")
	}
	ctx = db.WithExecution(ctx, exp.Revision, 0)
	ctx = execution.WithTaskReports(ctx, p.cfg.DataDir, p.cfg.Sandbox)
	ts := p.cfg.Store.ExplorationGraph(exp.ID)
	var preflight string
	if !p.cfg.SkipCompletionPrecheck {
		if proved, err := allGoalsProved(ctx, ts); err != nil {
			if gap := db.AsProofGap(err); gap != nil {
				preflight = gap.JSON()
			} else {
				return false, "", "", err
			}
		} else if proved {
			return true, p.synthesizeTaskSummary(ctx, exp, ts, AllGoalsVerifiedMessage(exp.OutputLocale)), "", nil
		}
	}
	if !TaskClockFrom(ctx).Final {
		automatic := true
		for _, ev := range events {
			switch ev.Kind {
			case "resume", "restart", "hint", "goal":
				if ev.IntentID == 0 {
					if err := ts.ClearProofGaps(ctx, 0); err != nil {
						return false, "", "", err
					}
				}
				automatic = false
			case "heartbeat", "start":
			default:
				automatic = false
			}
		}
		if automatic {
			if _, wait, err := ts.ProofWait(ctx, 0); err != nil || wait {
				return false, "", "", err
			}
		}
	}
	if wait, err := ts.WaitingForConfirmation(ctx); err != nil || wait {
		return false, "", "", err
	}
	if p.cfg.Compactor != nil {
		p.cfg.Compactor.OnPlannerRoundWithLocale(ctx, ts, exp.OutputLocale)
	}

	toolSet := NewToolSet(ts, "planner")
	toolSet.SetKillWork(p.cfg.KillWork)
	toolSet.SetSteerWork(p.cfg.SteerWork)
	toolSet.SetPauseTask(p.cfg.PauseTask)
	toolSet.SetSaveHandoff(func(hctx context.Context, h db.TaskHandoff) error {
		return p.cfg.Store.SaveExplorationHandoff(hctx, exp.ID, h)
	})
	if rootID, rerr := ts.OriginFactID(ctx); rerr == nil && rootID > 0 {
		toolSet.SetOwnerNode(rootID)
	}

	workDir := filepath.Join(p.cfg.DataDir, "explorations", fmt.Sprintf("%d", exp.ID))
	if sb := p.cfg.Sandbox; sb != nil && sb.Enabled() {
		sbProjectID := int64(0)
		if exp.ProjectID > 0 {
			if sel, serr := p.cfg.Store.EffectiveSessionTools(ctx, exp.ProjectID, "planner"); serr == nil && sel.Allows("domain_library") {
				sbProjectID = exp.ProjectID
			}
		}
		target := sandbox.Target{Scope: sandbox.ScopeTask, OwnerID: fmt.Sprint(exp.ID), ProjectID: sbProjectID}
		if p.cfg.Store.AgentHasEnabledSkill(ctx, exp.ProjectID, "planner", 0, skills.BitgetWalletName) && sb.WalletImageReady(ctx) {
			target.ImageOverride = sb.WalletImage()
		}
		sb.Acquire(target)
		defer sb.Release(target)
		ctx = sandbox.WithTarget(ctx, target)
		workDir = sb.Config().LocalRootFor(target)
	}
	visibleDir := plannerVisibleDir(workDir, p.cfg.Sandbox)
	_ = os.MkdirAll(workDir, 0o755)
	assembled, err := execution.AssembleSessionTools(ctx, execution.AssemblyConfig{
		CurrentEngine:  p.cfg.CurrentEngine,
		KnowledgeIndex: p.cfg.KnowledgeIndex,
		KnowledgeScope: exp.Description,
		TaskID:         exp.ID,
		Store:          p.cfg.Store,
		Sandbox:        p.cfg.Sandbox,
		DataDir:        p.cfg.DataDir,
		ProjectID:      exp.ProjectID,
		AgentRole:      "planner",
		WorkDir:        workDir,
		ExtraTools:     toolSet.PlannerTools(),
		TurboMode:      exp.TurboMode,
		OnSkillLoad: func(skillID int64, name string) {
			go func() {
				rCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_ = p.cfg.Store.RecordReactSkillUse(rCtx, exp.ProjectID, skillID, name, "planner", fmt.Sprintf("exp-%d-r%d", exp.ID, exp.RoundNo))
			}()
		},
	})
	if err != nil {
		return false, "", "", err
	}
	defer assembled.Cleanup()

	desc := exp.Description
	if runCtx, cerr := p.cfg.Store.ActiveRunContext(ctx, exp.ID, exp.Revision); cerr == nil && runCtx != "" {
		desc += runCtx
	}
	sysText := plannerDefaultPrompt + fmt.Sprintf("\n\nWorkspace directory: %s\nCurrent time: %s\nTask Goal: %s\nDescription: %s", visibleDir, time.Now().Format(time.RFC3339), exp.Goal, desc)
	if exp.TurboMode {
		sysText += "\n\nTurbo is enabled. Delegate only requested actions supported by the authorized tools. All project and task restrictions remain in force."
	}
	if exp.Handoff != nil {
		if raw, merr := json.Marshal(exp.Handoff); merr == nil {
			sysText += "\n\nCurrent saved continuity handoff state: " + string(raw)
		}
	}
	if cons, _ := ts.ListConstraints(ctx); len(cons) > 0 {
		var cb strings.Builder
		cb.WriteString("\n\nOperational Constraints:")
		for _, c := range cons {
			fmt.Fprintf(&cb, "\n- [%s] %s", strings.ToUpper(c.Mode), c.Rule)
		}
		sysText += cb.String()
	}
	sysText += "\n\n" + OutputLanguageGuidance(exp.OutputLocale, "planner")
	system, boundary := execution.DeferredSystem(sysText+assembled.DomainContext, assembled.Deferred)

	tc := TaskClockFrom(ctx)
	maxDur, clamped := clampMaxDuration(tc.DeadlineUnix, p.cfg.MaxDuration)
	if tc.Final {
		maxDur, clamped = p.cfg.MaxDuration, false
	}
	sessionID := fmt.Sprintf("exp%d-planner", exp.ID)
	if exp.Revision > 1 {
		sessionID += fmt.Sprintf("-r%d", exp.Revision)
	}
	ctx = intercept.WithReviewContext(ctx, workDir, intercept.ReviewBackground{})
	opts := agentcore.Options{
		Provider:        assembled.GuardProvider(p.cfg.Provider),
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           assembled.Tools,
		// Assembly already hides deferred tools and supplies their bound registry.
		// The SDK's Monitor would otherwise start commands outside our workspace guard.
		DisableBackgroundTasks: true,
		PermissionMode:         acperm.ModeBypass,
		Hooks:                  p.cfg.Hooks,
		BashEnv:                toolguard.EnsureTempEnv(workDir, nil),
		WorkingDir:             workDir,
		ToolOutputDir:          filepath.Join(workDir, ".tool-out"),
		MaxTurns:               p.cfg.MaxTurns,
		MaxDuration:            maxDur,
		Compaction:             compactionConfig(p.cfg.WindowTokens),
		Settlement:             wrapupSettlementForTaskWithLocale("planner", nil, clamped, exp.OutputLocale),
		NonStreaming:           p.cfg.NonStreaming != nil && p.cfg.NonStreaming(),
		MaxTokens:              maxTokensOrZero(p.cfg.MaxTokens),
	}
	if p.cfg.Transcripts != nil {
		opts.Transcript = p.cfg.Transcripts
		opts.SessionID = sessionID
	}
	configureSessionExtras(&opts, assembled.Selection, "planner", p.todoFor(exp.ID), p.cfg.NoaEnabled, p.cfg.DataDir, sessionID)
	ctx = attachSideCapture(ctx, &opts, sidequestion.Parent{Revision: exp.Revision, TaskID: exp.ID, ExplorationID: exp.ID, Role: "planner"}, p.cfg.Model, p.cfg.WindowTokens)

	s := agentcore.NewSession(opts)
	defer s.Close()
	if p.cfg.Transcripts != nil {
		_ = s.Resume(sessionID)
		assembled.RefreshHistory(s.Messages())
	}
	execution.SeedUnlockFromHistory(s.Messages(), assembled.UnlockSkill)

	prompt := buildPlannerWakePrompt(ctx, ts, events, tc.Final, p.todoFor(exp.ID).List())
	if preflight != "" {
		prompt += "\nSettlement blocked. Correct this gap even if goals are marked met: " + preflight
	}
	turn, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	stalled := &AbortCause{Code: "proof_stalled", Label: "proof_stalled", Summary: "Repeated proof failure. Awaiting a correction or new evidence."}
	inFlight := map[string]bool{}
	waitForTools := false
	text, reason, runErr := CaptureRunSession(turn, s, prompt, func(a db.Activity) {
		if a.Kind == "result" && context.Cause(turn) == stalled {
			return
		}
		if emit != nil {
			a.Worker = "planner"
			emit(a)
		}
		switch a.Kind {
		case "tool_use":
			inFlight[a.ToolUseID] = true
		case "tool_result":
			delete(inFlight, a.ToolUseID)
		}
		if a.Kind == "tool_result" && a.Tool == "prove_goal" && a.IsError {
			var gap db.ProofGap
			if json.Unmarshal([]byte(a.Detail), &gap) == nil && gap.Stalled {
				waitForTools = true
			}
		}
		if waitForTools && len(inFlight) == 0 && a.Kind == "tool_result" {
			if _, all, err := ts.ProofWait(ctx, 0); err == nil && all {
				stop(stalled)
			}
			waitForTools = false
		}
		if toolSet.PausedForOperator && len(inFlight) == 0 && a.Kind == "tool_result" {
			stop(&AbortCause{Code: "operator_pause", Label: "operator_pause", Summary: toolSet.PauseReason})
		}
	})
	if cause := context.Cause(turn); cause == stalled {
		return false, stalled.Summary, reason, nil
	} else if ac, ok := cause.(*AbortCause); ok && ac.Code == "operator_pause" {
		return false, ac.Summary, reason, nil
	}
	if toolSet.GoalMet {
		return true, p.synthesizeTaskSummary(ctx, exp, ts, toolSet.Reason), reason, runErr
	}
	return false, firstLine(text, 240), reason, runErr
}

func buildPlannerWakePrompt(ctx context.Context, ts graphStore, evs []TriggerEvent, final bool, todos []actool.Todo) string {
	var b strings.Builder
	if final {
		b.WriteString("FINAL PLANNER ROUND (task deadline reached): Review all gathered facts and close met goals via prove_goal. Do NOT create new intents.")
	} else {
		b.WriteString("Evaluate the current exploration graph and decide next actions.")
	}
	if len(evs) > 0 {
		b.WriteString("\n\nTriggers since last round:")
		for _, ev := range evs {
			switch ev.Kind {
			case "done":
				fmt.Fprintf(&b, "\n- Intent #%d completed: %s", ev.IntentID, ev.Detail)
				if snippet := workerOutputSnippet(ctx, ts, ev.IntentID, 400); snippet != "" {
					fmt.Fprintf(&b, "\n  Output snippet: %s", snippet)
				}
			case "goal":
				fmt.Fprintf(&b, "\n- New goal(s): %s", strings.Join(ev.Goals, "; "))
			case "hint":
				if ev.IntentID > 0 {
					fmt.Fprintf(&b, "\n- Intent #%d: %s", ev.IntentID, ev.Detail)
				} else if len(ev.Hints) > 0 {
					fmt.Fprintf(&b, "\n- New hint(s): %s", strings.Join(ev.Hints, "; "))
				} else {
					fmt.Fprintf(&b, "\n- Update: %s", ev.Detail)
				}
			case "blocked", "exhausted":
				fmt.Fprintf(&b, "\n- Intent #%d %s: %s", ev.IntentID, ev.Kind, ev.Detail)
			case "cancelled":
				fmt.Fprintf(&b, "\n- Intent #%d cancelled: %s", ev.IntentID, ev.Detail)
			default:
				fmt.Fprintf(&b, "\n- Event (%s): %s", ev.Kind, ev.Detail)
			}
		}
	}
	if len(todos) > 0 {
		b.WriteString("\n\nPlanner Todos:")
		for _, td := range todos {
			fmt.Fprintf(&b, "\n- [%s] %s", td.Status, td.Content)
		}
	}
	if ts != nil {
		if ov, err := BuildGraphOverview(ctx, ts, defaultWakeOverviewChars); err == nil && strings.TrimSpace(ov) != "" {
			b.WriteString("\n\nCurrent Graph Overview:\n")
			b.WriteString(ov)
		}
	}
	return b.String()
}

func workerOutputSnippet(ctx context.Context, ts graphStore, intentID int64, maxLen int) string {
	if ts == nil || intentID <= 0 {
		return ""
	}
	status, err := ts.IntentSummary(ctx, intentID)
	if err != nil {
		return ""
	}
	return firstLine(strings.TrimSpace(status.Output), maxLen)
}

func maxTokensOrZero(fn func() int) int {
	if fn == nil {
		return 0
	}
	return fn()
}

func plannerVisibleDir(workDir string, sb *sandbox.Manager) string {
	if sb != nil && sb.Enabled() {
		return sandbox.ContainerWorkDir
	}
	return workDir
}
