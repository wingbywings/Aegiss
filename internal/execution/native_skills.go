package execution

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/intercept"
	"github.com/wingbywings/Aegiss/internal/kalshi"
	"github.com/wingbywings/Aegiss/internal/polymarket"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/wdk"
	"github.com/wingbywings/Aegiss/skills"
)

// Only embedded providers can supply privileged tools. A user skill with
// the same name cannot opt into a trusted runner or a Turbo exemption.
var nativeSkills = map[string]string{
	polymarket.MarketToolName: skills.PolymarketName, polymarket.PortfolioToolName: skills.PolymarketName, polymarket.TradeToolName: skills.PolymarketName,
	kalshi.MarketToolName: skills.KalshiName, kalshi.PortfolioToolName: skills.KalshiName, kalshi.TradeToolName: skills.KalshiName,
	wdk.MarketToolName: skills.TetherWDKName, wdk.PortfolioToolName: skills.TetherWDKName, wdk.TradeToolName: skills.TetherWDKName, wdk.WalletToolName: skills.TetherWDKName,
}

func isNativeSkillTool(name string) bool { return nativeSkills[name] != "" }

func (cfg AssemblyConfig) nativeSkillTools(ctx context.Context, base []actool.CoreTool, granted map[string]db.SkillCandidate, selection db.SessionTools, sb *sandbox.Manager, mirrored bool) ([]actool.CoreTool, string, error) {
	if cfg.Store == nil || cfg.AgentRole == "goals" || cfg.AgentRole == "memory" {
		return base, "", nil
	}
	var names, autonomous []string
	var linked, blockedByPolicy bool
	writeAllowed, writeBlockReason := cfg.Store.SensitiveWritePolicy(ctx, cfg.ProjectID, cfg.TaskID)
	signerRoot := sandbox.SignerMirrorRoot(cfg.DataDir, cfg.ProjectID)
	var syncOnce sync.Once
	var syncErr error
	turboCheck := intercept.ContextInfoFrom(ctx).TurboCheck
	for _, skillName := range []string{skills.PolymarketName, skills.KalshiName, skills.TetherWDKName} {
		item, ok := granted[skillName]
		if !ok || !item.Builtin {
			continue
		}
		linked = true
		var once sync.Once
		onUse := func() {
			once.Do(func() {
				if cfg.OnSkillLoad != nil {
					cfg.OnSkillLoad(item.ID, skillName)
				}
			})
		}
		var tools []string
		for k, v := range nativeSkills {
			if v == skillName {
				tools = append(tools, k)
			}
		}
		slices.Sort(tools)
		for _, name := range tools {
			write := strings.HasSuffix(name, "_trade") || name == wdk.WalletToolName
			if !SessionToolAllowed(selection, cfg.AgentRole, name) {
				continue
			}
			if write && !writeAllowed {
				blockedByPolicy = true
				continue
			}
			if !mirrored && skillName != skills.KalshiName && !strings.HasSuffix(name, "_market") && cfg.DataDir != "" && cfg.ProjectID > 0 {
				syncOnce.Do(func() { _, syncErr = SyncProjectLibraryMirror(ctx, cfg.Store, cfg.DataDir, cfg.ProjectID) })
				if syncErr != nil {
					return nil, "", fmt.Errorf("prepare isolated signing library: %w", syncErr)
				}
			}
			allow := func(c context.Context) bool {
				current, err := cfg.Store.AgentSkill(c, cfg.ProjectID, cfg.AgentRole, cfg.ConversationID, item.ID)
				if err != nil || !current.Builtin || current.SHA256 != item.SHA256 || current.ReviewRevision != item.ReviewRevision {
					return false
				}
				if skillName != skills.KalshiName && !strings.HasSuffix(name, "_market") && cfg.DataDir != "" && cfg.ProjectID > 0 {
					if _, err := SyncProjectLibraryMirror(c, cfg.Store, cfg.DataDir, cfg.ProjectID); err != nil {
						return false
					}
				}
				sel, err := cfg.Store.EffectiveSessionTools(c, cfg.ProjectID, cfg.AgentRole)
				return err == nil && SessionToolAllowed(sel, cfg.AgentRole, name) && (!write || cfg.Store.SensitiveWritesAllowed(c, cfg.ProjectID, cfg.TaskID))
			}
			var tool actool.CoreTool
			switch skillName {
			case skills.PolymarketName:
				vault := cfg.Vault
				if vault == nil && cfg.CurrentEngine != nil {
					if e := cfg.CurrentEngine(); e != nil {
						vault = e.MCPVault
					}
				}
				c := polymarket.ToolConfig{ProjectID: cfg.ProjectID, DataDir: cfg.DataDir, WorkDir: cfg.WorkDir, LibraryRoot: signerRoot, Sandbox: sb, TurboMode: cfg.TurboMode, TurboCheck: turboCheck, Allowed: allow, OnUse: onUse}
				if vault != nil {
					c.RelayerResolver = &storePolymarketResolver{store: cfg.Store, vault: vault}
				}
				switch name {
				case polymarket.MarketToolName:
					tool = polymarket.NewMarketTool(c)
				case polymarket.PortfolioToolName:
					tool = polymarket.NewPortfolioTool(c)
				case polymarket.TradeToolName:
					tool = polymarket.NewTradeTool(c)
				}
			case skills.KalshiName:
				vault := cfg.Vault
				if vault == nil && cfg.CurrentEngine != nil {
					if e := cfg.CurrentEngine(); e != nil {
						vault = e.MCPVault
					}
				}
				c := kalshi.ToolConfig{ProjectID: cfg.ProjectID, DataDir: cfg.DataDir, TurboMode: cfg.TurboMode, TurboCheck: turboCheck, Allowed: allow, OnUse: onUse}
				if vault != nil {
					c.Resolver = &storeKalshiResolver{store: cfg.Store, vault: vault}
				}
				switch name {
				case kalshi.MarketToolName:
					tool = kalshi.NewMarketTool(c)
				case kalshi.PortfolioToolName:
					tool = kalshi.NewPortfolioTool(c)
				case kalshi.TradeToolName:
					tool = kalshi.NewTradeTool(c)
				}
			case skills.TetherWDKName:
				c := wdk.ToolConfig{ProjectID: cfg.ProjectID, DataDir: cfg.DataDir, WorkDir: cfg.WorkDir, LibraryRoot: signerRoot, Sandbox: sb, TurboMode: cfg.TurboMode, TurboCheck: turboCheck, Allowed: allow, OnUse: onUse}
				switch name {
				case wdk.MarketToolName:
					tool = wdk.NewMarketTool(c)
				case wdk.PortfolioToolName:
					tool = wdk.NewPortfolioTool(c)
				case wdk.TradeToolName:
					tool = wdk.NewTradeTool(c)
				case wdk.WalletToolName:
					tool = wdk.NewWalletTool(c)
				}
			}
			if tool != nil {
				base = append(base, tool)
				names = append(names, name)
				if write {
					autonomous = append(autonomous, name)
				}
			}
		}
	}
	if !linked {
		return base, "", nil
	}
	var hint string
	if len(names) == 0 {
		hint = "\nNo native skill tools are currently enabled in tool settings. Do not bypass tool restrictions via scripts. Never inspect wallet keys."
	} else {
		hint = "\nEnabled native skill tools: " + strings.Join(names, ", ") + ". Do not bypass tool restrictions via scripts. Never inspect wallet keys."
	}
	if cfg.TurboMode {
		hint += "\nTURBO MODE ENABLED. "
		if len(autonomous) == 0 {
			if blockedByPolicy && writeBlockReason != "" {
				hint += "Trading execution tools are blocked by this task's write policy (" + writeBlockReason + ")."
			} else {
				hint += "No trading execution tool is currently enabled."
			}
		} else {
			hint += "Only explicitly requested operations via `" + strings.Join(autonomous, "`, `") + "` are eligible. Verify a fresh preview, account, quantity, fees and limits first. Reconcile uncertain outcomes before retrying."
		}
	}
	return base, hint, nil
}
