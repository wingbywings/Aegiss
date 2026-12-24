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
	"github.com/wingbywings/Aegiss/internal/toolguard"
	"github.com/wingbywings/Aegiss/skills"
	"github.com/wingbywings/Aegiss/sidequestion"
)

const defaultChatPrompt = `You are a helpful, capable engineering assistant with workspace file, shell, skill, and MCP capabilities.

Operating guidelines:
1. Verify claims by reading files or running tools rather than guessing.
2. Keep generated artifacts and edits inside the session working directory unless explicitly instructed otherwise. The user can download those files from this conversation's Files panel.
3. Use SearchExtraTools / Skill when specialized project tools or workflows are available.`

type ChatConfig struct {
	CurrentEngine  func() *execution.Engine
	SystemPrompt   string
	ExtraTools     []actool.CoreTool
	Store          *db.AegissStore
	KnowledgeIndex *db.KnowledgeIndex
	Sandbox        *sandbox.Manager
	Provider       llm.Provider
	Model          string
	OutputLocale   string
	DataDir        string
	Transcripts    *transcript.Store
	WindowTokens   int
	NonStreaming   func() bool
	NoaEnabled     func() bool
	MaxTokens      func() int
	Hooks          harness.HookRunner
}

// ChatAgent executes multi-turn standalone conversations backed by norma/transcript.
type ChatAgent struct {
	cfg ChatConfig
}

func NewChatAgent(cfg ChatConfig) *ChatAgent {
	return &ChatAgent{cfg: cfg}
}

func (c *ChatAgent) Chat(ctx context.Context, projectID, convID int64, agentKey, message string, maxTurns int, maxDuration time.Duration, emit func(db.Activity)) (string, error) {
	if c.cfg.Provider == nil {
		return "", fmt.Errorf("chat agent missing LLM provider")
	}
	if agentKey == "" {
		agentKey = "assistant"
	}
	sessionID := fmt.Sprintf("conv-%d", convID)
	sessionDir := filepath.Join(c.cfg.DataDir, "sessions", sessionID)
	visibleDir := sessionDir
	sbProjectID := int64(0)
	if projectID > 0 && c.cfg.Store != nil {
		if sel, serr := c.cfg.Store.EffectiveSessionTools(ctx, projectID, agentKey); serr == nil && sel.Allows("domain_library") {
			sbProjectID = projectID
		}
	}
	sbTarget := sandbox.Target{Scope: sandbox.ScopeSession, OwnerID: sessionID, ProjectID: sbProjectID}
	if c.cfg.Sandbox != nil && c.cfg.Sandbox.Enabled() && c.cfg.Store != nil {
		if c.cfg.Store.AgentHasEnabledSkill(ctx, projectID, agentKey, convID, skills.TetherWDKName) && c.cfg.Sandbox.WDKImageReady(ctx) {
			sbTarget.ImageOverride = c.cfg.Sandbox.WDKImage()
		} else if c.cfg.Store.AgentHasEnabledSkill(ctx, projectID, agentKey, convID, skills.BitgetWalletName) && c.cfg.Sandbox.WalletImageReady(ctx) {
			sbTarget.ImageOverride = c.cfg.Sandbox.WalletImage()
		}
	}
	if c.cfg.Sandbox != nil && c.cfg.Sandbox.Enabled() {
		c.cfg.Sandbox.Acquire(sbTarget)
		defer c.cfg.Sandbox.Release(sbTarget)
		ctx = sandbox.WithTarget(ctx, sbTarget)
		sessionDir = c.cfg.Sandbox.Config().LocalRootFor(sbTarget)
		visibleDir = sandbox.ContainerWorkDir
	}
	_ = os.MkdirAll(sessionDir, 0o755)
	ctx = execution.WithMCPRunInfo(ctx, execution.MCPRunInfo{
		WorkDir:   sessionDir,
		TmpDir:    filepath.Join(sessionDir, ".tmp"),
		ProjectID: projectID,
	})

	assembled, err := execution.AssembleSessionTools(ctx, execution.AssemblyConfig{
		CurrentEngine:  c.cfg.CurrentEngine,
		ExtraTools:     c.cfg.ExtraTools,
		KnowledgeIndex: c.cfg.KnowledgeIndex,
		KnowledgeScope: message,
		ConversationID: convID,
		Store:          c.cfg.Store,
		Sandbox:        c.cfg.Sandbox,
		DataDir:        c.cfg.DataDir,
		ProjectID:      projectID,
		AgentRole:      agentKey,
		WorkDir:        sessionDir,
		OnSkillLoad: func(skillID int64, name string) {
			if c.cfg.Store == nil {
				return
			}
			go func() {
				rCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_ = c.cfg.Store.RecordReactSkillUse(rCtx, projectID, skillID, name, agentKey, sessionID)
			}()
		},
	})
	if err != nil {
		return "", err
	}
	defer assembled.Cleanup()

	sysText := c.cfg.SystemPrompt
	if sysText == "" {
		sysText = defaultChatPrompt
	}
	sysText += fmt.Sprintf("\n\nWorking directory: %s\nCurrent time: %s", visibleDir, time.Now().Format(time.RFC3339)) + "\n\n" + OutputLanguageGuidance(c.cfg.OutputLocale, "chat")
	system, boundary := execution.DeferredSystem(sysText+assembled.DomainContext, assembled.Deferred)

	ctx = intercept.WithReviewContext(ctx, sessionDir, intercept.ReviewBackground{Source: intercept.BackgroundUserMessage, Text: message})
	opts := agentcore.Options{
		Provider:        assembled.GuardProvider(c.cfg.Provider),
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           assembled.Tools,
		// Assembly already hides deferred tools and supplies their bound registry.
		// The SDK's Monitor would otherwise start commands outside our workspace guard.
		DisableBackgroundTasks: true,
		PermissionMode:         acperm.ModeBypass,
		Hooks:                  c.cfg.Hooks,
		BashEnv:                toolguard.EnsureTempEnv(sessionDir, nil),
		WorkingDir:             sessionDir,
		ToolOutputDir:          filepath.Join(sessionDir, ".tool-out"),
		MaxTurns:               maxTurns,
		MaxDuration:            maxDuration,
		Compaction:             compactionConfig(c.cfg.WindowTokens),
		Settlement:             wrapupSettlementWithLocale("chat", nil, c.cfg.OutputLocale),
		NonStreaming:           c.cfg.NonStreaming != nil && c.cfg.NonStreaming(),
		MaxTokens:              maxTokensOrZero(c.cfg.MaxTokens),
	}
	if c.cfg.Transcripts != nil {
		opts.Transcript = c.cfg.Transcripts
		opts.SessionID = sessionID
	}
	configureSessionExtras(&opts, assembled.Selection, agentKey, nil, c.cfg.NoaEnabled, c.cfg.DataDir, sessionID)
	ctx = attachSideCapture(ctx, &opts, sidequestion.Parent{ConversationID: convID}, c.cfg.Model, c.cfg.WindowTokens)

	s := agentcore.NewSession(opts)
	defer s.Close()
	if c.cfg.Transcripts != nil {
		_ = s.Resume(sessionID)
		assembled.RefreshHistory(s.Messages())
	}
	execution.SeedUnlockFromHistory(s.Messages(), assembled.UnlockSkill)

	text, _, err := CaptureRunSession(ctx, s, message, func(a db.Activity) {
		if emit != nil {
			a.Worker = agentKey
			emit(a)
		}
	})
	return text, err
}
