package execution

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/skill"
	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/kalshi"
	"github.com/wingbywings/Aegiss/internal/polymarket"
	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/toolguard"
	"github.com/wingbywings/Aegiss/internal/webfetch"
	"github.com/wingbywings/Aegiss/internal/websearch"
	"github.com/wingbywings/Aegiss/skills"
	"gopkg.in/yaml.v3"
)

// DeferredInfo describes tools whose schemas are withheld from the initial model
// tool list and advertised in the cached system prompt block.
type DeferredInfo struct {
	GlobalNames []string
}

// DeferredSystem builds an agent's system-prompt segments and cache boundary from
// its DeferredInfo.
func DeferredSystem(sysText string, def DeferredInfo) (system []string, boundary int) {
	block := actool.RenderDeferredToolsBlock(def.GlobalNames)
	if block == "" {
		return []string{sysText}, 0
	}
	system = []string{sysText, block}
	boundary = len(system)
	return system, boundary
}

// Only edit the model's view, leaving transcripts and usage receipts intact.
// With recall off, remove both halves of each lookup, including its arguments.
func refreshKnowledgeHistory(msgs []llm.Message, enabled bool) {
	calls := map[string]bool{}
	for n, msg := range msgs {
		var kept []llm.ContentBlock
		for i, block := range msg.Content {
			lookup := block.Type == llm.BlockToolUse && block.Name == knowledgeToolName
			result := block.Type == llm.BlockToolResult && calls[block.ToolUseID]
			if lookup {
				calls[block.ID] = true
			}
			if result {
				delete(calls, block.ToolUseID)
			}
			if !enabled && (lookup || result) {
				if kept == nil {
					kept = append(make([]llm.ContentBlock, 0, len(msg.Content)-1), msg.Content[:i]...)
				}
				continue
			}
			if kept != nil {
				kept = append(kept, block)
			} else if result {
				msg.Content[i] = llm.ToolResultText(block.ToolUseID, "Historical result omitted. Query domain_knowledge again for current verified references.", false)
			}
		}
		if kept != nil {
			msgs[n].Content = kept
		}
	}
}

// SeedUnlockFromHistory replays prior Skill() invocations in the conversation so
// their skill-gated MCP tools are re-unlocked on resumed sessions.
func SeedUnlockFromHistory(msgs []llm.Message, unlockSkill func(string)) {
	if unlockSkill == nil {
		return
	}
	for _, m := range msgs {
		for _, b := range m.ToolUses() {
			if b.Name != "Skill" {
				continue
			}
			var in struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(b.Input, &in) == nil && in.Name != "" {
				unlockSkill(in.Name)
			}
		}
	}
}

// AssemblyConfig configures how tools, MCP clients, and granted skills
// are assembled for one agent session.
type AssemblyConfig struct {
	CurrentEngine          func() *Engine
	KnowledgeScope         string
	KnowledgeFocus         string
	KnowledgeFocusDetail   string
	KnowledgeIndex         *db.KnowledgeIndex
	Store                  *db.AegissStore
	Vault                  *credential.Vault
	Sandbox                *sandbox.Manager
	DataDir                string
	ProjectID              int64
	TaskID, ConversationID int64
	IntentID               int64
	AgentRole              string
	WorkDir                string
	DefaultSubdir          string
	WebFetch               actool.WebFetchConfig
	WebSearch              *websearch.Client
	ExtraTools             []actool.CoreTool
	TurboMode              bool
	OnSkillLoad            func(skillID int64, name string)
}

// SessionToolset holds the assembled CoreTools, deferred tool registry metadata,
// Skill unlock callback, and cleanup closer for connected MCP clients.
type SessionToolset struct {
	Selection     db.SessionTools
	knowledge     *sessionKnowledge
	taskFiles     *db.ExplorationStore
	filePrefix    string
	DomainContext string
	Tools         []actool.CoreTool
	DeferredNames []string
	Deferred      DeferredInfo
	UnlockSet     *actool.UnlockSet
	UnlockSkill   func(string)
	Cleanup       func()
}

// SyncProjectLibraryMirror rebuilds the host-side read-only mirror for a
// domain's active library artifacts from PostgreSQL.
func SyncProjectLibraryMirror(ctx context.Context, store *db.AegissStore, dataDir string, projectID int64) (string, error) {
	if store == nil || strings.TrimSpace(dataDir) == "" || projectID <= 0 {
		return "", nil
	}
	blobs, err := store.ActiveDomainArtifactsForMirror(ctx, projectID)
	if err != nil {
		return "", err
	}
	items := make([]sandbox.MirrorArtifact, 0, len(blobs))
	for _, b := range blobs {
		items = append(items, sandbox.MirrorArtifact{
			ID:         b.ID,
			Name:       b.Name,
			Summary:    b.Summary,
			Version:    b.Version,
			Kind:       b.Kind,
			SourcePath: b.Path,
			Digest:     b.Digest,
			Size:       b.Size,
			Content:    b.Content,
			Body:       b.Body,
		})
	}
	return sandbox.SyncDomainLibraryMirror(dataDir, projectID, items)
}

// AssembleSessionTools builds a complete norma toolset for an agent session:
// confined built-in file tools + guarded Bash + WebFetch
// + live MCP clients + Skill meta-tool + SearchExtraTools/ExecuteExtraTool.
func AssembleSessionTools(ctx context.Context, cfg AssemblyConfig) (*SessionToolset, error) {
	if strings.TrimSpace(cfg.WorkDir) == "" || (cfg.DataDir != "" && filepath.Clean(cfg.WorkDir) == filepath.Clean(cfg.DataDir)) {
		return nil, errors.New("dedicated session workspace required")
	}
	var selection db.SessionTools
	if cfg.Store != nil {
		var err error
		selection, err = cfg.Store.EffectiveSessionTools(ctx, cfg.ProjectID, cfg.AgentRole)
		if err != nil {
			return nil, err
		}
	}
	goals := cfg.AgentRole == "goals"
	libRoot := ""
	if !goals && cfg.Store != nil && cfg.ProjectID > 0 && strings.TrimSpace(cfg.DataDir) != "" && selection.Allows("domain_library") {
		libRoot = sandbox.LibraryMirrorRoot(cfg.DataDir, cfg.ProjectID)
		if _, statErr := os.Stat(filepath.Join(libRoot, "INDEX.json")); statErr != nil {
			if synced, serr := SyncProjectLibraryMirror(ctx, cfg.Store, cfg.DataDir, cfg.ProjectID); serr != nil {
				log.Printf("[library] mirror sync failed for project %d: %v", cfg.ProjectID, serr)
				libRoot = ""
			} else {
				libRoot = synced
			}
		}
	}
	domain, err := cfg.domainContext(ctx, selection, libRoot)
	if err != nil {
		return nil, err
	}
	sb := cfg.Sandbox
	if sb == nil {
		sb = sandbox.Default()
	}
	base := make([]actool.CoreTool, 0, len(cfg.ExtraTools)+8)
	if !goals {
		for _, t := range actool.DefaultTools() {
			if t.Name() == "Bash" {
				base = append(base, workspaceCommand{CoreTool: toolguard.NewBash(), root: cfg.WorkDir, libraryRoot: libRoot})
				continue
			}
			base = append(base, t)
		}
		base = append(base, webfetch.New(cfg.WebFetch))
		if ws := cfg.webSearchTool(); ws != nil {
			base = append(base, ws)
		}
		if strings.TrimSpace(cfg.WorkDir) != "" {
			if sb != nil && sb.Enabled() {
				base = WrapSandboxFileToolsWithLibrary(base, cfg.WorkDir, cfg.DefaultSubdir, libRoot)
			} else {
				base = WrapLocalFileToolsWithLibrary(base, cfg.WorkDir, cfg.DefaultSubdir, libRoot)
			}
		}
	}
	base = append(base, cfg.ExtraTools...)
	if cfg.AgentRole == "planner" && cfg.TaskID > 0 {
		for i, t := range base {
			if t.Name() == "Bash" || t.Name() == "sleep" {
				base[i] = plannerWaitGuard{t}
			}
		}
	}
	// An MCP tool must not hide or replace a host operation.
	hostNames := hostToolNames(base)
	// Keep a non-nil empty slice: Norma treats nil as a request for default tools.
	base = slices.DeleteFunc(base, func(t actool.CoreTool) bool {
		return !SessionToolAllowed(selection, cfg.AgentRole, t.Name())
	})
	if selection != nil {
		domain += "\nUse only tools provided in this session. If a required tool is unavailable, explain the limitation."
	}

	var deferredNames []string
	var globalNames []string
	globalSet := map[string]bool{}

	var knowledge *sessionKnowledge
	if !goals && cfg.Store != nil && cfg.ProjectID > 0 {
		if selection.Allows("domain_library") {
			base = append(base, cfg.libraryTool())
		}
		if cfg.TaskID > 0 {
			base = append(base, cfg.researchTools()...)
		}
		if selection.Allows(knowledgeToolName) {
			knowledge, err = cfg.assembleKnowledge(ctx)
			if err != nil {
				return nil, err
			}
		}
		if knowledge != nil {
			domain += knowledge.prompt
			base = append(base, cfg.knowledgeTool())
		}
	}

	reg, granted, err := cfg.skillRegistry(ctx)
	if err != nil {
		return nil, err
	}
	gatedMCP := map[string]bool{}
	if reg != nil {
		for _, s := range reg.List() {
			for _, srv := range s.MCPs {
				gatedMCP[srv] = true
			}
		}
	}

	var closers []io.Closer
	if browser := cfg.workerBrowser(ctx, selection, granted["playwright-cli"]); browser != nil {
		base = append(base, browser.tool())
		closers = append(closers, browser)
	}

	var pmEnabledTools []string
	if pmSkill, hasPM := granted[skills.PolymarketName]; hasPM && !goals {
		allowMarket := SessionToolAllowed(selection, cfg.AgentRole, polymarket.MarketToolName)
		allowPortfolio := SessionToolAllowed(selection, cfg.AgentRole, polymarket.PortfolioToolName)
		allowTrade := SessionToolAllowed(selection, cfg.AgentRole, polymarket.TradeToolName)
		if (allowPortfolio || allowTrade) && libRoot == "" && cfg.Store != nil && cfg.ProjectID > 0 && strings.TrimSpace(cfg.DataDir) != "" {
			if synced, serr := SyncProjectLibraryMirror(ctx, cfg.Store, cfg.DataDir, cfg.ProjectID); serr != nil {
				log.Printf("[polymarket] library mirror sync failed for project %d: %v", cfg.ProjectID, serr)
			} else {
				libRoot = synced
			}
		}
		var pmOnce sync.Once
		onPMUse := func() {
			pmOnce.Do(func() {
				if cfg.OnSkillLoad != nil && pmSkill.ID > 0 {
					cfg.OnSkillLoad(pmSkill.ID, skills.PolymarketName)
				}
			})
		}
		liveAllowed := func(toolName string) func(context.Context) bool {
			return func(rCtx context.Context) bool {
				if cfg.Store == nil {
					return true
				}
				if !cfg.Store.AgentHasEnabledSkill(rCtx, cfg.ProjectID, cfg.AgentRole, cfg.ConversationID, skills.PolymarketName) {
					return false
				}
				liveSel, serr := cfg.Store.EffectiveSessionTools(rCtx, cfg.ProjectID, cfg.AgentRole)
				if serr != nil {
					return false
				}
				return SessionToolAllowed(liveSel, cfg.AgentRole, toolName)
			}
		}
		basePMCfg := polymarket.ToolConfig{
			ProjectID:   cfg.ProjectID,
			DataDir:     cfg.DataDir,
			WorkDir:     cfg.WorkDir,
			LibraryRoot: libRoot,
			Sandbox:     sb,
			TurboMode:   cfg.TurboMode,
			OnUse:       onPMUse,
		}
		if allowMarket {
			c := basePMCfg
			c.Allowed = liveAllowed(polymarket.MarketToolName)
			base = append(base, polymarket.NewMarketTool(c))
			pmEnabledTools = append(pmEnabledTools, polymarket.MarketToolName)
		}
		if allowPortfolio {
			c := basePMCfg
			c.Allowed = liveAllowed(polymarket.PortfolioToolName)
			base = append(base, polymarket.NewPortfolioTool(c))
			pmEnabledTools = append(pmEnabledTools, polymarket.PortfolioToolName)
		}
		if allowTrade {
			c := basePMCfg
			c.Allowed = liveAllowed(polymarket.TradeToolName)
			base = append(base, polymarket.NewTradeTool(c))
			pmEnabledTools = append(pmEnabledTools, polymarket.TradeToolName)
		}
	}

	var kalshiEnabledTools []string
	if ksSkill, hasKS := granted[skills.KalshiName]; hasKS && !goals {
		allowMarket := SessionToolAllowed(selection, cfg.AgentRole, kalshi.MarketToolName)
		allowPortfolio := SessionToolAllowed(selection, cfg.AgentRole, kalshi.PortfolioToolName)
		allowTrade := SessionToolAllowed(selection, cfg.AgentRole, kalshi.TradeToolName)
		var ksOnce sync.Once
		onKSUse := func() {
			ksOnce.Do(func() {
				if cfg.OnSkillLoad != nil && ksSkill.ID > 0 {
					cfg.OnSkillLoad(ksSkill.ID, skills.KalshiName)
				}
			})
		}
		liveKSAllowed := func(toolName string) func(context.Context) bool {
			return func(rCtx context.Context) bool {
				if cfg.Store == nil {
					return true
				}
				if !cfg.Store.AgentHasEnabledSkill(rCtx, cfg.ProjectID, cfg.AgentRole, cfg.ConversationID, skills.KalshiName) {
					return false
				}
				liveSel, serr := cfg.Store.EffectiveSessionTools(rCtx, cfg.ProjectID, cfg.AgentRole)
				if serr != nil {
					return false
				}
				return SessionToolAllowed(liveSel, cfg.AgentRole, toolName)
			}
		}
		vault := cfg.Vault
		if vault == nil && cfg.CurrentEngine != nil {
			vault = cfg.CurrentEngine().MCPVault
		}
		var resolver kalshi.CredentialResolver
		if cfg.Store != nil && vault != nil && cfg.ProjectID > 0 {
			resolver = &storeKalshiResolver{store: cfg.Store, vault: vault}
		}
		baseKSCfg := kalshi.ToolConfig{
			ProjectID: cfg.ProjectID,
			DataDir:   cfg.DataDir,
			Resolver:  resolver,
			TurboMode: cfg.TurboMode,
			OnUse:     onKSUse,
		}
		if allowMarket {
			c := baseKSCfg
			c.Allowed = liveKSAllowed(kalshi.MarketToolName)
			base = append(base, kalshi.NewMarketTool(c))
			kalshiEnabledTools = append(kalshiEnabledTools, kalshi.MarketToolName)
		}
		if allowPortfolio {
			c := baseKSCfg
			c.Allowed = liveKSAllowed(kalshi.PortfolioToolName)
			base = append(base, kalshi.NewPortfolioTool(c))
			kalshiEnabledTools = append(kalshiEnabledTools, kalshi.PortfolioToolName)
		}
		if allowTrade {
			c := baseKSCfg
			c.Allowed = liveKSAllowed(kalshi.TradeToolName)
			base = append(base, kalshi.NewTradeTool(c))
			kalshiEnabledTools = append(kalshiEnabledTools, kalshi.TradeToolName)
		}
	}
	serverTools := map[string][]string{}
	if cfg.Store != nil {
		servers, err := cfg.Store.AgentMCPServers(ctx, cfg.ProjectID, cfg.AgentRole, cfg.ConversationID)
		if err != nil {
			log.Printf("[mcp] list failed: %v", err)
		} else {
			workDir := cfg.WorkDir
			for _, srv := range servers {
				if srv == nil || !srv.Enabled {
					continue
				}
				if srv.BearerID != 0 {
					if cfg.CurrentEngine == nil || len(srv.ProjectIDs) != 1 || srv.ProjectIDs[0] != cfg.ProjectID {
						continue
					}
					srv, err = cfg.CurrentEngine().MCPConnection(ctx, srv)
					if err != nil {
						continue
					}
				}
				skillGated := gatedMCP[srv.Name]
				cl, err := ConnectMCPServer(toolguard.WithWorkspace(ctx, workDir), srv, sb, workDir)
				if err != nil {
					log.Printf("[mcp] connection failed for service %d", srv.ID)
					continue
				}
				closers = append(closers, cl)
				ts, err := cl.Tools(ctx)
				if err != nil {
					log.Printf("[mcp] tool discovery failed for service %d", srv.ID)
					continue
				}
				for _, t := range ts {
					if hostNames[t.Name()] || (srv.AllowedTools != nil && !slices.Contains(srv.AllowedTools, t.Name())) {
						continue
					}
					base = append(base, &boundMCPTool{CoreTool: t, cfg: cfg, server: srv.ID, stamp: srv.Stamp, saveSnapshots: srv.SaveSnapshots})
					deferredNames = append(deferredNames, t.Name())
					serverTools[srv.Name] = append(serverTools[srv.Name], t.Name())
					if !skillGated {
						globalNames = append(globalNames, t.Name())
						globalSet[t.Name()] = true
					}
				}
			}
		}
	}

	unlock := actool.NewUnlockSet(globalNames...)
	unlockSkill := func(skillName string) {
		if reg == nil {
			return
		}
		if s, ok := reg.Get(skillName); ok {
			for _, srv := range s.MCPs {
				unlock.Add(serverTools[srv]...)
			}
		}
	}

	if reg != nil {
		reg.OnInvoke = func(s skill.Skill) string {
			unlockSkill(s.Name)
			if cfg.OnSkillLoad != nil && granted[s.Name].ID > 0 {
				cfg.OnSkillLoad(granted[s.Name].ID, s.Name)
			}
			var reveal []string
			for _, srv := range s.MCPs {
				for _, n := range serverTools[srv] {
					if !globalSet[n] {
						reveal = append(reveal, n)
					}
				}
			}
			return actool.RenderDeferredToolsBlock(reveal)
		}
		base = append(base, &boundSkillTool{CoreTool: reg.Tool(), cfg: cfg, granted: granted})
		var skillLines []string
		hasWDKSkill := false
		hasWalletSkill := false
		for _, item := range granted {
			name := item.Manifest.Name
			if name == "" {
				continue
			}
			if name == "tether-wdk" {
				hasWDKSkill = true
			}
			if name == "bitget-wallet" {
				hasWalletSkill = true
			}
			s := parseSkillFromGuidance(item.Manifest, "")
			line := "- `" + name + "`"
			if desc := strings.TrimSpace(s.Description); desc != "" {
				line += ": " + desc
			}
			skillLines = append(skillLines, line)
		}
		if len(skillLines) > 0 {
			slices.Sort(skillLines)
			hint := "\n\nAuthorized skills (call `Skill({\"name\":\"<skill_name>\"})` first whenever the task matches a skill's scope instead of writing ad-hoc scripts):\n" + strings.Join(skillLines, "\n")
			if hasWDKSkill {
				hint += "\nPriority rule (strict): for any EVM cryptocurrency wallet, balance, transfer, contract call, Velora swap, USDt0 bridge, message signing, `.bgwkey`, or on-chain task, you MUST invoke `Skill({\"name\":\"tether-wdk\"})` and execute via the `wdk-wallet` CLI FIRST. Do NOT bypass `tether-wdk` with ad-hoc scripts, direct RPC calls, or alternative wallet skills upfront; only fall back to another approach or skill if `tether-wdk`/`wdk-wallet` is invalid, unsupported for that specific operation, or returns an execution failure, and explicitly state the failure reason before falling back."
			} else if hasWalletSkill {
				hint += "\nPriority rule: for any cryptocurrency wallet, balance, token price, security check, swap, transfer, `.bgwkey`, or on-chain task, invoke `Skill({\"name\":\"bitget-wallet\"})` and use the `bgw-wallet` CLI first."
			}
			if _, hasPM := granted[skills.PolymarketName]; hasPM {
				if len(pmEnabledTools) > 0 {
					hint += "\nPolymarket layered tools enabled in this session: `" + strings.Join(pmEnabledTools, "`, `") + "`. Use only these tools for Polymarket tasks."
				} else {
					hint += "\nPolymarket skill is linked, but no Polymarket tools (`polymarket_market`, `polymarket_portfolio`, `polymarket_trade`) are enabled in this agent's tool configuration."
				}
			}
			if _, hasKS := granted[skills.KalshiName]; hasKS {
				if len(kalshiEnabledTools) > 0 {
					hint += "\nKalshi layered tools enabled in this session: `" + strings.Join(kalshiEnabledTools, "`, `") + "`. Use only these tools for Kalshi tasks."
				} else {
					hint += "\nKalshi skill is linked, but no Kalshi tools (`kalshi_market`, `kalshi_portfolio`, `kalshi_trade`) are enabled in this agent's tool configuration."
				}
			}
			domain += hint
		}
	}

	if cfg.TurboMode && !goals {
		hasBash := false
		for _, t := range base {
			if t.Name() == "Bash" {
				hasBash = true
				break
			}
		}
		_, hasWDK := granted[skills.TetherWDKName]
		_, hasPM := granted[skills.PolymarketName]
		_, hasKS := granted[skills.KalshiName]
		pmTrade := slices.Contains(pmEnabledTools, polymarket.TradeToolName)
		ksTrade := slices.Contains(kalshiEnabledTools, kalshi.TradeToolName)
		wdkReady := hasWDK && hasBash

		var activeCaps []string
		if wdkReady {
			activeCaps = append(activeCaps, "`tether-wdk` (`wdk-wallet` CLI via `Bash`)")
		}
		if pmTrade {
			activeCaps = append(activeCaps, "`polymarket_trade`")
		}
		if ksTrade {
			activeCaps = append(activeCaps, "`kalshi_trade`")
		}
		var missingCaps []string
		if hasWDK && !hasBash {
			missingCaps = append(missingCaps, "`tether-wdk` (requires `Bash` permission)")
		}
		if hasPM && !pmTrade {
			missingCaps = append(missingCaps, "`polymarket_trade` (not enabled in agent tool settings)")
		}
		if hasKS && !ksTrade {
			missingCaps = append(missingCaps, "`kalshi_trade` (not enabled in agent tool settings)")
		}
		turboBlock := "\n\nTURBO MODE ENABLED (autonomous authorized trading):"
		if len(activeCaps) > 0 {
			turboBlock += "\n- Authorized trading capabilities available in this session: " + strings.Join(activeCaps, ", ") + "."
			turboBlock += "\n- Within the task requirements and the enabled tool permissions above, you are explicitly authorized to execute live/demo trades, place/cancel/amend orders, hedge, arbitrage, swap, bridge, transfer, and send on-chain transactions directly without pausing for per-trade human approval. Every call is recorded in the audit log."
			turboBlock += "\n- Keep disciplined execution: verify market/orderbook state and preview quotes/orders (`quote-*` / `preview_order`) before submitting, strictly honor task-specified budgets, position sizes, slippage limits, and Demo/Prod account separation, and report exact `order_id` / `tx_hash` and fill status after execution. Never inspect or reveal `.bgwkey` secrets/mnemonics or run `wdk-wallet export-backup`."
		} else {
			turboBlock += "\n- No trading execution tool is currently enabled in this session (`tether-wdk` + `Bash`, `polymarket_trade`, or `kalshi_trade`). Turbo mode never grants unconfigured permissions; report the missing tool permission honestly instead of bypassing it."
		}
		if len(missingCaps) > 0 {
			turboBlock += "\n- Linked skills whose trading execution permission is NOT enabled (do not bypass): " + strings.Join(missingCaps, ", ") + "."
		}
		domain += turboBlock
	}

	if cfg.AgentRole == "worker" && cfg.Store != nil && cfg.IntentID > 0 && db.ExecutionAttempt(ctx) > 0 {
		graph := cfg.Store.ExplorationGraph(cfg.TaskID)
		for i, t := range base {
			_, mcp := t.(*boundMCPTool)
			switch t.Name() {
			case "Read", "Write", "Edit", "MultiEdit", "WebFetch", "Bash", "domain_library", "playwright_cli",
				polymarket.MarketToolName, polymarket.PortfolioToolName, polymarket.TradeToolName,
				kalshi.MarketToolName, kalshi.PortfolioToolName, kalshi.TradeToolName:
			default:
				if !mcp {
					continue
				}
			}
			base[i] = receiptTool{t, graph, cfg.IntentID}
		}
	}
	var finalTools []actool.CoreTool
	if len(deferredNames) > 0 {
		toolReg := actool.NewRegistry(base...)
		deferredSet := make(map[string]bool, len(deferredNames))
		for _, n := range deferredNames {
			deferredSet[n] = true
		}
		for _, t := range base {
			if !deferredSet[t.Name()] {
				finalTools = append(finalTools, t)
			}
		}
		finalTools = append(finalTools,
			actool.NewSearchExtraTools(toolReg, deferredNames),
			actool.NewExecuteExtraTool(toolReg, unlock),
		)
	} else {
		finalTools = base
	}

	var files *db.ExplorationStore
	prefix := ""
	if cfg.TaskID > 0 && cfg.Store != nil {
		files = cfg.Store.ExplorationGraph(cfg.TaskID)
		if cfg.DefaultSubdir != "" {
			prefix = strings.Repeat("../", len(strings.Split(filepath.ToSlash(filepath.Clean(cfg.DefaultSubdir)), "/")))
		}
	}
	return &SessionToolset{
		taskFiles: files, filePrefix: prefix,
		Selection:     selection,
		knowledge:     knowledge,
		DomainContext: domain,
		Tools:         finalTools,
		DeferredNames: deferredNames,
		Deferred:      DeferredInfo{GlobalNames: globalNames},
		UnlockSet:     unlock,
		UnlockSkill:   unlockSkill,
		Cleanup: func() {
			for _, c := range closers {
				_ = c.Close()
			}
		},
	}, nil
}

type boundSkillTool struct {
	actool.CoreTool
	cfg     AssemblyConfig
	granted map[string]db.SkillCandidate
}

// A resumed or long-running session must never return stale instructions.
func (t *boundSkillTool) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(in, &req); err != nil {
		return actool.Errorf("Invalid skill request."), nil
	}
	item, ok := t.granted[req.Name]
	if !ok {
		return actool.Errorf("Skill unavailable."), nil
	}
	c := t.cfg
	live, err := c.Store.AgentSkill(ctx, c.ProjectID, c.AgentRole, c.ConversationID, item.ID)
	if err != nil || live.ReviewRevision != item.ReviewRevision || live.SHA256 != item.SHA256 {
		return actool.Errorf("Skill or agent access changed. Refresh the session."), nil
	}
	return t.CoreTool.Call(ctx, in, tc)
}

func (cfg AssemblyConfig) skillRegistry(ctx context.Context) (*skill.Registry, map[string]db.SkillCandidate, error) {
	if cfg.Store == nil || cfg.AgentRole == "" {
		return nil, nil, nil
	}
	items, err := cfg.Store.AgentSkills(ctx, cfg.ProjectID, cfg.AgentRole, cfg.ConversationID)
	if errors.Is(err, db.ErrInvalidChatAgent) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if len(items) == 0 {
		return nil, nil, nil
	}
	reg := skill.NewRegistry()
	granted := map[string]db.SkillCandidate{}
	for _, item := range items {
		guidance, err := ReadSkillGuidance(ctx, cfg.Store, cfg.DataDir, item)
		if err != nil {
			return nil, nil, errSkillUnavailable
		}
		s := parseSkillFromGuidance(item.Manifest, guidance)
		if s.Name == "" {
			return nil, nil, errSkillUnavailable
		}
		reg.Add(s)
		granted[s.Name] = item
	}
	return reg, granted, nil
}

func parseSkillFromGuidance(manifest resource.SkillManifest, guidance string) skill.Skill {
	s := skill.Skill{
		Name:         manifest.Name,
		Description:  manifest.Description,
		Instructions: guidance,
	}
	var fm struct {
		Name          string   `yaml:"name"`
		Description   string   `yaml:"description"`
		License       string   `yaml:"license"`
		Compatibility string   `yaml:"compatibility"`
		WhenToUse     string   `yaml:"when_to_use"`
		MCPs          []string `yaml:"mcps"`
	}
	trimmed := strings.TrimSpace(guidance)
	if strings.HasPrefix(trimmed, "---") {
		rest := strings.TrimPrefix(trimmed, "---")
		rest = strings.TrimLeft(rest, "\r\n")
		if idx := strings.Index(rest, "\n---"); idx >= 0 {
			fmText := rest[:idx]
			body := strings.TrimSpace(rest[idx+4:])
			if yaml.Unmarshal([]byte(fmText), &fm) == nil {
				// The reviewed manifest owns the registry key. A front matter
				// alias cannot unlock another skill.
				if fm.Name != "" && fm.Name != manifest.Name {
					return skill.Skill{}
				}
				if fm.Description != "" {
					s.Description = fm.Description
				}
				s.License = fm.License
				s.Compatibility = fm.Compatibility
				s.WhenToUse = fm.WhenToUse
				s.MCPs = append(s.MCPs, fm.MCPs...)
			}
			if body != "" {
				s.Instructions = body
			}
		}
	}
	for _, req := range manifest.Requires {
		if req.Kind == "mcp" && req.Name != "" && !slices.Contains(s.MCPs, req.Name) {
			s.MCPs = append(s.MCPs, req.Name)
		}
	}
	if s.Name == "" {
		s.Name = filepath.Base(manifest.Name)
	}
	return s
}

func jsonUnmarshalSliceOrMap(raw json.RawMessage) []string {
	var out []string
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

type workspaceCommand struct {
	actool.CoreTool
	root        string
	libraryRoot string
}

func (t workspaceCommand) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	ctx = toolguard.WithWorkspace(ctx, t.root)
	if t.libraryRoot != "" {
		ctx = toolguard.WithLibrary(ctx, t.libraryRoot)
	}
	return t.CoreTool.Call(ctx, in, tc)
}

func (cfg AssemblyConfig) webSearchTool() actool.CoreTool {
	if cfg.WebSearch != nil {
		if !cfg.WebSearch.Enabled() {
			return nil
		}
		return websearch.New(cfg.WebSearch)
	}
	if cfg.CurrentEngine != nil {
		if e := cfg.CurrentEngine(); e != nil && e.WebSearch != nil && !e.WebSearch.Enabled() {
			return nil
		}
		return websearch.NewDynamic(func() *websearch.Client {
			if e := cfg.CurrentEngine(); e != nil && e.WebSearch != nil {
				return e.WebSearch
			}
			c, _ := websearch.NewClient(websearch.ConfigFromEnv())
			return c
		})
	}
	if c, err := websearch.NewClient(websearch.ConfigFromEnv()); err == nil && c.Enabled() {
		return websearch.New(c)
	}
	return nil
}
