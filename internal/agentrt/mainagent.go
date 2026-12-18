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
	"github.com/Autumn-27/norma/transcript"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/intercept"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/sidequestion"
)

const mainAgentDefaultPrompt = `You are the supervising MainAgent assisting the operator with an active exploration task.

Operating guidelines:
1. Inspect exploration progress with graph_overview, node_detail, list_worker_traces, and get_worker_output.
2. Use add_hint, create_goal, or add_constraint to steer the Planner when the operator asks for adjustments.
3. Inspect or verify workspace files directly before answering operator questions.`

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

	workDir := filepath.Join(m.cfg.DataDir, "explorations", fmt.Sprintf("%d", exp.ID))
	visibleDir := workDir
	if sb := m.cfg.Sandbox; sb != nil && sb.Enabled() {
		target := sandbox.Target{Scope: sandbox.ScopeTask, OwnerID: fmt.Sprint(exp.ID)}
		sb.Acquire(target)
		defer sb.Release(target)
		ctx = sandbox.WithTarget(ctx, target)
		workDir = sb.Config().LocalRootFor(target)
		visibleDir = sandbox.ContainerWorkDir
	}
	_ = os.MkdirAll(workDir, 0o755)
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
		ExtraTools:     toolSet.MainAgentTools(),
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
	sysText := mainAgentDefaultPrompt + fmt.Sprintf("\n\nTask Goal: %s\nWorkspace: %s\nCurrent time: %s", exp.Goal, visibleDir, time.Now().Format(time.RFC3339)) + "\n\n" + OutputLanguageGuidance(locale, "mainagent")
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
	configureSessionExtras(&opts, assembled.Selection, nil, m.cfg.NoaEnabled, m.cfg.DataDir, sessionID)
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
