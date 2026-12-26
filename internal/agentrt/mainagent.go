package agentrt

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
	"github.com/wingbywings/Aegiss/sidequestion"
	"github.com/wingbywings/Aegiss/skills"
)

const mainAgentDefaultPrompt = `You are the supervising MainAgent for the current exploration task. You manage the task; the Planner plans and Workers execute.

Operating guidelines:
1. Inspect progress with get_task_status, graph_overview, node_detail, list_worker_traces, get_worker_trace, get_worker_output, and read-only workspace tools.
2. When the operator changes requirements, asks to redo work, or asks to restart and implement, revise the task and hand execution back to the Planner and Workers:
   - If the task is achieved, failed, or cancelled, call restart_task first.
   - If the task is paused, call resume_task after revisions.
   - Update the task goal or description with update_task when the operator changes the brief.
   - Add verifiable goals, constraints, and planner hints that capture the operator's decisions.
   - Prefer revise_and_restart when the operator asks to change details and restart in one request.
3. After a successful revision or restart, report that the Planner and Workers have taken over. Do not wait in this turn for the whole task to finish.
4. Use pause_task, resume_task, resize_task, and control_worker to manage live work. Do not cancel the task.
5. If the task paused because a write or unverifiable command is unconfirmed, first help the operator inspect the receipts, commands, and files named in the Planner notice. Call resume_task only after the operator confirms those items. Read-only interrupted commands stay with the Planner and do not need a resume.
6. Answer operator questions from observed task state and files. When summarizing task results for the operator, focus on final decision-useful conclusions in plain, human-friendly language and omit raw process/intermediate data unless the operator asks for troubleshooting details. Do not implement code, run pipelines, or produce deliverables yourself.`

type MainAgentConfig struct {
	CurrentEngine  func() *execution.Engine
	Store          *db.AegissStore
	KnowledgeIndex *db.KnowledgeIndex
	Sandbox        *sandbox.Manager
	Provider       llm.Provider
	Model          string
	OutputLocale   string
	DataDir        string
	Transcripts    *transcript.Store
	WindowTokens   int
	MaxTurns       int
	NonStreaming   func() bool
	NoaEnabled     func() bool
	MaxTokens      func() int
	Hooks          harness.HookRunner
	NotifyWake     func()
	ControlTools   []actool.CoreTool
}

type MainAgent struct {
	cfg MainAgentConfig
}

func NewMainAgent(cfg MainAgentConfig) *MainAgent {
	return &MainAgent{cfg: cfg}
}

func (m *MainAgent) Chat(ctx context.Context, exp *db.Exploration, message string, emit func(db.Activity)) (string, error) {
	if m.cfg.Provider == nil || exp == nil || m.cfg.Store == nil {
		return "", fmt.Errorf("mainagent missing required dependencies")
	}
	ts := m.cfg.Store.ExplorationGraph(exp.ID)
	toolSet := NewToolSet(ts, "mainagent")
	toolSet.SetNotify(m.cfg.NotifyWake)
	toolSet.SetRequireOpen(func(ctx context.Context) error {
		current, err := m.cfg.Store.GetExploration(ctx, exp.ID)
		if err != nil {
			return err
		}
		if current == nil {
			return fmt.Errorf("task not found")
		}
		if current.Status != "open" {
			return fmt.Errorf("task is %s; restart or resume it before revising goals, hints, or constraints", current.Status)
		}
		return nil
	})

	workDir := filepath.Join(m.cfg.DataDir, "explorations", fmt.Sprintf("%d", exp.ID))
	visibleDir := workDir
	if sb := m.cfg.Sandbox; sb != nil && sb.Enabled() {
		sbProjectID := int64(0)
		if exp.ProjectID > 0 {
			if sel, serr := m.cfg.Store.EffectiveSessionTools(ctx, exp.ProjectID, "mainagent"); serr == nil && sel.Allows("domain_library") {
				sbProjectID = exp.ProjectID
			}
		}
		target := sandbox.Target{Scope: sandbox.ScopeTask, OwnerID: fmt.Sprint(exp.ID), ProjectID: sbProjectID}
		if m.cfg.Store.AgentHasEnabledSkill(ctx, exp.ProjectID, "mainagent", 0, skills.TetherWDKName) && sb.WDKImageReady(ctx) {
			target.ImageOverride = sb.WDKImage()
		} else if m.cfg.Store.AgentHasEnabledSkill(ctx, exp.ProjectID, "mainagent", 0, skills.BitgetWalletName) && sb.WalletImageReady(ctx) {
			target.ImageOverride = sb.WalletImage()
		}
		sb.Acquire(target)
		defer sb.Release(target)
		ctx = sandbox.WithTarget(ctx, target)
		workDir = sb.Config().LocalRootFor(target)
		visibleDir = sandbox.ContainerWorkDir
	}
	_ = os.MkdirAll(workDir, 0o755)
	extra := append([]actool.CoreTool{}, toolSet.MainAgentTools()...)
	extra = append(extra, m.cfg.ControlTools...)
	assembled, err := execution.AssembleSessionTools(ctx, execution.AssemblyConfig{
		CurrentEngine:  m.cfg.CurrentEngine,
		KnowledgeIndex: m.cfg.KnowledgeIndex,
		KnowledgeScope: exp.Description + " " + message,
		TaskID:         exp.ID,
		Store:          m.cfg.Store,
		Sandbox:        m.cfg.Sandbox,
		DataDir:        m.cfg.DataDir,
		ProjectID:      exp.ProjectID,
		AgentRole:      "mainagent",
		WorkDir:        workDir,
		ExtraTools:     extra,
		OnSkillLoad: func(skillID int64, name string) {
			go func() {
				rCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_ = m.cfg.Store.RecordReactSkillUse(rCtx, exp.ProjectID, skillID, name, "mainagent", fmt.Sprintf("exp-%d", exp.ID))
			}()
		},
	})
	if err != nil {
		return "", err
	}
	defer assembled.Cleanup()

	locale := NormalizeLocale(m.cfg.OutputLocale)
	if locale == "" {
		locale = NormalizeLocale(exp.OutputLocale)
	}
	sysText := mainAgentDefaultPrompt + fmt.Sprintf("\n\nTask Goal: %s\nDescription: %s\nStatus: %s\nWorkspace: %s\nCurrent time: %s", exp.Goal, exp.Description, exp.Status, visibleDir, time.Now().Format(time.RFC3339)) + "\n\n" + OutputLanguageGuidance(locale, "mainagent")
	system, boundary := execution.DeferredSystem(sysText+assembled.DomainContext, assembled.Deferred)

	sessionID := fmt.Sprintf("exp%d-main", exp.ID)
	ctx = intercept.WithReviewContext(ctx, workDir, intercept.ReviewBackground{Source: intercept.BackgroundUserMessage, Text: message})
	opts := agentcore.Options{
		Provider:        assembled.GuardProvider(m.cfg.Provider),
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           assembled.Tools,
		// Assembly already hides deferred tools and supplies their bound registry.
		// The SDK's Monitor would otherwise start commands outside our workspace guard.
		DisableBackgroundTasks: true,
		PermissionMode:         acperm.ModeBypass,
		Hooks:                  m.cfg.Hooks,
		WorkingDir:             workDir,
		ToolOutputDir:          filepath.Join(workDir, ".tool-out"),
		MaxTurns:               m.cfg.MaxTurns,
		Compaction:             compactionConfig(m.cfg.WindowTokens),
		Settlement:             wrapupSettlementWithLocale("mainagent", nil, locale),
		NonStreaming:           m.cfg.NonStreaming != nil && m.cfg.NonStreaming(),
		MaxTokens:              maxTokensOrZero(m.cfg.MaxTokens),
	}
	if m.cfg.Transcripts != nil {
		opts.Transcript = m.cfg.Transcripts
		opts.SessionID = sessionID
	}
	configureSessionExtras(&opts, assembled.Selection, "mainagent", nil, m.cfg.NoaEnabled, m.cfg.DataDir, sessionID)
	ctx = attachSideCapture(ctx, &opts, sidequestion.Parent{TaskID: exp.ID, ExplorationID: exp.ID, Role: "mainagent"}, m.cfg.Model, m.cfg.WindowTokens)

	s := agentcore.NewSession(opts)
	defer s.Close()
	if m.cfg.Transcripts != nil {
		_ = s.Resume(sessionID)
		assembled.RefreshHistory(s.Messages())
	}
	execution.SeedUnlockFromHistory(s.Messages(), assembled.UnlockSkill)

	text, _, err := CaptureRunSession(ctx, s, message, func(a db.Activity) {
		if emit != nil {
			a.Worker = "mainagent"
			emit(a)
		}
	})
	return text, err
}
