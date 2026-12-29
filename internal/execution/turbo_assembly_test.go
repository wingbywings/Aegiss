package execution

import (
	"slices"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/kalshi"
	"github.com/wingbywings/Aegiss/internal/polymarket"
	"github.com/wingbywings/Aegiss/internal/wdk"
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
	var ksCand, pmCand, wdkCand db.SkillCandidate
	for _, item := range list {
		switch item.Manifest.Name {
		case skills.KalshiName:
			ksCand = item
		case skills.PolymarketName:
			pmCand = item
		case skills.TetherWDKName:
			wdkCand = item
		}
	}
	ksCand, err = s.ReviewSkillCandidate(ctx, ksCand.ID, ksCand.ReviewRevision, ksCand.SHA256, "enabled")
	check(err)
	pmCand, err = s.ReviewSkillCandidate(ctx, pmCand.ID, pmCand.ReviewRevision, pmCand.SHA256, "enabled")
	check(err)
	wdkCand, err = s.ReviewSkillCandidate(ctx, wdkCand.ID, wdkCand.ReviewRevision, wdkCand.SHA256, "enabled")
	check(err)
	check(s.SaveSkillSelection(ctx, 0, "worker", 1, []int64{ksCand.ID, pmCand.ID, wdkCand.ID}))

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

	// Explicitly enabling kalshi_trade + polymarket_trade + wdk_wallet unlocks all with Turbo descriptions.
	check(s.SaveGlobalTools(ctx, "worker", 2, db.SessionTools{kalshi.MarketToolName, kalshi.TradeToolName, polymarket.MarketToolName, polymarket.TradeToolName, wdk.WalletToolName}))
	set2, err := AssembleSessionTools(ctx, cfg)
	check(err)
	t.Cleanup(set2.Cleanup)
	if !has(set2, kalshi.TradeToolName) || !has(set2, polymarket.TradeToolName) || !has(set2, wdk.WalletToolName) {
		t.Fatal("expected enabled trade and wallet tools assembled in turbo mode")
	}
	if !strings.Contains(set2.DomainContext, "TURBO MODE ENABLED") ||
		!strings.Contains(set2.DomainContext, "`polymarket_trade`") ||
		!strings.Contains(set2.DomainContext, "`kalshi_trade`") ||
		!strings.Contains(set2.DomainContext, "`wdk_wallet`") {
		t.Fatalf("expected active turbo capabilities in domain context, got: %s", set2.DomainContext)
	}
	for _, tool := range set2.Tools {
		if tool.Name() == kalshi.TradeToolName || tool.Name() == polymarket.TradeToolName || tool.Name() == wdk.WalletToolName {
			if strings.Contains(tool.Description(), "强制人工审批") || strings.Contains(tool.Description(), "默认触发人工审批") {
				t.Fatalf("expected turbo description for %s, got: %s", tool.Name(), tool.Description())
			}
			if !strings.Contains(tool.Description(), "Turbo") {
				t.Fatalf("expected Turbo mention in %s description, got: %s", tool.Name(), tool.Description())
			}
		}
	}
}

func TestProjectSkillCeilingAndReadOnlyTask(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "alpha", "alpha")
	must(err)
	q, err := s.CreateProject(ctx, "beta", "beta")
	must(err)
	cat, err := s.ListSkillCandidates(ctx, 0, 100)
	must(err)
	for _, i := range cat {
		if i.Manifest.Name == skills.KalshiName {
			_, err = s.ReviewSkillCandidate(ctx, i.ID, i.ReviewRevision, i.SHA256, "enabled")
			must(err)
			must(s.SaveSkillSelection(ctx, 0, "worker", 1, []int64{i.ID}))
		}
	}
	must(s.SaveGlobalTools(ctx, "worker", 1, db.SessionTools{"kalshi_market", "kalshi_trade"}))
	task, err := s.CreateExplorationWithFilesLocaleAndTurbo(ctx, p.ID, nil, "", "只读研究，不执行交易", 1, 0, false, nil, "zh", true)
	must(err)
	cfg := AssemblyConfig{Store: s, AgentRole: "worker", ProjectID: p.ID, TaskID: task.ID, WorkDir: t.TempDir(), DataDir: t.TempDir(), TurboMode: true}
	set, err := AssembleSessionTools(ctx, cfg)
	must(err)
	defer set.Cleanup()
	var market actool.CoreTool
	for _, tool := range set.Tools {
		if tool.Name() == "kalshi_trade" {
			t.Fatal("read-only task granted writes")
		}
		if tool.Name() == "kalshi_market" {
			market = tool
		}
	}
	if market == nil {
		t.Fatal("missing market tool")
	}
	if !strings.Contains(set.DomainContext, "read_only_directive") {
		t.Fatalf("expected read_only_directive block reason in domain context, got: %s", set.DomainContext)
	}
	liftedTask, err := s.CreateExplorationWithFilesLocaleAndTurbo(ctx, p.ID, nil, "", `完整继承 #30 的目标与约束，但【解除"到期前 30 分钟禁止交易"限制】，实际完成套利交易。`, 1, 0, false, nil, "zh", true)
	must(err)
	liftedCfg := AssemblyConfig{Store: s, AgentRole: "worker", ProjectID: p.ID, TaskID: liftedTask.ID, WorkDir: t.TempDir(), DataDir: t.TempDir(), TurboMode: true}
	lifted, err := AssembleSessionTools(ctx, liftedCfg)
	must(err)
	defer lifted.Cleanup()
	if !slices.ContainsFunc(lifted.Tools, func(tool actool.CoreTool) bool { return tool.Name() == "kalshi_trade" }) {
		t.Fatalf("expected lifted-restriction task to keep kalshi_trade, got context: %s", lifted.DomainContext)
	}
	policy, err := s.ProjectSkillPolicy(ctx, p.ID)
	must(err)
	if policy.Allowed != nil || policy.Revision != 1 {
		t.Fatal(policy)
	}
	policy.Allowed = []string{}
	must(s.SaveProjectSkillPolicy(ctx, p.ID, policy))
	if s.AgentHasEnabledSkill(ctx, p.ID, "worker", 0, skills.KalshiName) || !s.AgentHasEnabledSkill(ctx, q.ID, "worker", 0, skills.KalshiName) {
		t.Fatal("wrong project scope")
	}
	if err = s.SaveProjectSkillPolicy(ctx, p.ID, policy); err != db.ErrAegissStale {
		t.Fatal(err)
	}
	fresh, err := AssembleSessionTools(ctx, cfg)
	must(err)
	defer fresh.Cleanup()
	if strings.Contains(strings.ToLower(fresh.DomainContext), "kalshi") {
		t.Fatal("unlinked provider leaked")
	}
	result, err := market.Call(ctx, []byte(`{"action":"invalid"}`), nil)
	must(err)
	if !result.IsError {
		t.Fatal("revoked tool ran")
	}
}
