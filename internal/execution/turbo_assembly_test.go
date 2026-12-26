package execution

import (
	"slices"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/kalshi"
	"github.com/wingbywings/Aegiss/internal/polymarket"
	"github.com/wingbywings/Aegiss/skills"
)

func TestTurboAssemblyRespectsToolPermissions(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "TURBO", "turbo-test")
	check(err)
	task, err := s.CreateExplorationWithFilesLocaleAndTurbo(ctx, p.ID, nil, "", "turbo trade", 1, 0, false, nil, "zh", true)
	check(err)
	if !task.TurboMode {
		t.Fatal("expected created task to persist turbo_mode=true")
	}

	list, err := s.ListSkillCandidates(ctx, 0, 100)
	check(err)
	var ksCand, pmCand db.SkillCandidate
	for _, item := range list {
		switch item.Manifest.Name {
		case skills.KalshiName:
			ksCand = item
		case skills.PolymarketName:
			pmCand = item
		}
	}
	ksCand, err = s.ReviewSkillCandidate(ctx, ksCand.ID, ksCand.ReviewRevision, ksCand.SHA256, "enabled")
	check(err)
	pmCand, err = s.ReviewSkillCandidate(ctx, pmCand.ID, pmCand.ReviewRevision, pmCand.SHA256, "enabled")
	check(err)
	check(s.SaveSkillSelection(ctx, 0, "worker", 1, []int64{ksCand.ID, pmCand.ID}))

	cfg := AssemblyConfig{Store: s, ProjectID: p.ID, TaskID: task.ID, AgentRole: "worker", DataDir: t.TempDir(), WorkDir: t.TempDir(), TurboMode: true}
	has := func(set *SessionToolset, name string) bool {
		return slices.ContainsFunc(set.Tools, func(tool actool.CoreTool) bool { return tool.Name() == name })
	}

	// Default tool settings: kalshi_trade & polymarket_trade stay off even in Turbo mode.
	check(s.SaveGlobalTools(ctx, "worker", 1, nil))
	set, err := AssembleSessionTools(ctx, cfg)
	check(err)
	t.Cleanup(set.Cleanup)
	if has(set, kalshi.TradeToolName) || has(set, polymarket.TradeToolName) {
		t.Fatal("turbo mode must never bypass disabled trade tools")
	}
	if !strings.Contains(set.DomainContext, "No trading execution tool is currently enabled") {
		t.Fatalf("expected missing-permission turbo notice, got: %s", set.DomainContext)
	}

	// Explicitly enabling kalshi_trade + polymarket_trade unlocks both with Turbo descriptions.
	check(s.SaveGlobalTools(ctx, "worker", 2, db.SessionTools{kalshi.MarketToolName, kalshi.TradeToolName, polymarket.MarketToolName, polymarket.TradeToolName}))
	set2, err := AssembleSessionTools(ctx, cfg)
	check(err)
	t.Cleanup(set2.Cleanup)
	if !has(set2, kalshi.TradeToolName) || !has(set2, polymarket.TradeToolName) {
		t.Fatal("expected enabled trade tools assembled in turbo mode")
	}
	if !strings.Contains(set2.DomainContext, "TURBO MODE ENABLED") ||
		!strings.Contains(set2.DomainContext, "`polymarket_trade`") ||
		!strings.Contains(set2.DomainContext, "`kalshi_trade`") {
		t.Fatalf("expected active turbo capabilities in domain context, got: %s", set2.DomainContext)
	}
	for _, tool := range set2.Tools {
		if tool.Name() == kalshi.TradeToolName || tool.Name() == polymarket.TradeToolName {
			if strings.Contains(tool.Description(), "强制人工审批") || strings.Contains(tool.Description(), "默认触发人工审批") {
				t.Fatalf("expected turbo description for %s, got: %s", tool.Name(), tool.Description())
			}
			if !strings.Contains(tool.Description(), "Turbo") {
				t.Fatalf("expected Turbo mention in %s description, got: %s", tool.Name(), tool.Description())
			}
		}
	}
}
