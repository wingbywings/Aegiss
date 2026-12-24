package execution

import (
	"slices"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/polymarket"
	"github.com/wingbywings/Aegiss/skills"
)

func TestPolymarketSkillGatingAndDefaultOff(t *testing.T) {
	// 1. Without polymarket skill linked, all 3 tools are marked unavailable="skill".
	noSkill := SessionToolCatalog("worker", nil, nil)
	byKey := map[string]SessionToolChoice{}
	for _, c := range noSkill {
		byKey[c.Key] = c
	}
	for _, name := range []string{polymarket.MarketToolName, polymarket.PortfolioToolName, polymarket.TradeToolName} {
		c, ok := byKey[name]
		if !ok {
			t.Fatalf("missing catalog entry %s", name)
		}
		if c.Unavailable != "skill" || c.RequiredSkill != skills.PolymarketName || c.Group != "skill" {
			t.Fatalf("expected %s gated by skill, got %+v", name, c)
		}
	}

	// 2. With polymarket skill linked, all 3 tools unlock for worker; only market is on by default.
	withSkill := SessionToolCatalog("worker", nil, map[string]bool{skills.PolymarketName: true})
	byKey = map[string]SessionToolChoice{}
	for _, c := range withSkill {
		byKey[c.Key] = c
	}
	for _, name := range []string{polymarket.MarketToolName, polymarket.PortfolioToolName, polymarket.TradeToolName} {
		if byKey[name].Unavailable != "" {
			t.Fatalf("expected %s unlocked with polymarket skill, got %+v", name, byKey[name])
		}
	}
	if byKey[polymarket.MarketToolName].DefaultOff {
		t.Fatal("polymarket_market should not be default_off")
	}
	if !byKey[polymarket.PortfolioToolName].DefaultOff || !byKey[polymarket.TradeToolName].DefaultOff {
		t.Fatal("polymarket_portfolio and polymarket_trade must be default_off")
	}

	// 3. SessionToolAllowed enforces default-off on nil selection and respects explicit selections.
	if !SessionToolAllowed(nil, "worker", polymarket.MarketToolName) {
		t.Fatal("expected polymarket_market allowed when following defaults")
	}
	if SessionToolAllowed(nil, "worker", polymarket.PortfolioToolName) {
		t.Fatal("expected polymarket_portfolio denied when following defaults")
	}
	if SessionToolAllowed(nil, "worker", polymarket.TradeToolName) {
		t.Fatal("expected polymarket_trade denied when following defaults")
	}
	sel := db.SessionTools{polymarket.MarketToolName, polymarket.PortfolioToolName}
	if !SessionToolAllowed(sel, "worker", polymarket.MarketToolName) || !SessionToolAllowed(sel, "worker", polymarket.PortfolioToolName) || SessionToolAllowed(sel, "worker", polymarket.TradeToolName) {
		t.Fatal("explicit SessionTools selection not respected for polymarket tools")
	}

	// 4. goals and memory roles keep unavailable="role" even when skill is enabled.
	for _, role := range []string{"goals", "memory"} {
		cat := SessionToolCatalog(role, nil, map[string]bool{skills.PolymarketName: true})
		for _, c := range cat {
			if c.RequiredSkill == skills.PolymarketName && c.Unavailable != "role" {
				t.Fatalf("role %s should keep %s unavailable=role, got %q", role, c.Key, c.Unavailable)
			}
		}
	}

	// 5. hostToolNames protects all 3 tools from being shadowed by external MCP tools.
	hosts := hostToolNames(nil)
	for _, name := range []string{polymarket.MarketToolName, polymarket.PortfolioToolName, polymarket.TradeToolName} {
		if !hosts[name] {
			t.Fatalf("hostToolNames missing %s", name)
		}
	}
}

func TestPolymarketAssemblyWithStore(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "PM", "pm-test")
	check(err)
	task, err := s.CreateExploration(ctx, p.ID, nil, "", "verify pm", 1, 0)
	check(err)

	// Locate and enable built-in polymarket skill.
	list, err := s.ListSkillCandidates(ctx, 0, 100)
	check(err)
	var pmCand db.SkillCandidate
	for _, item := range list {
		if item.Manifest.Name == skills.PolymarketName {
			pmCand = item
			break
		}
	}
	if pmCand.ID == 0 {
		t.Fatal("built-in polymarket skill not installed in test store")
	}
	pmCand, err = s.ReviewSkillCandidate(ctx, pmCand.ID, pmCand.ReviewRevision, pmCand.SHA256, "enabled")
	check(err)

	cfg := AssemblyConfig{Store: s, ProjectID: p.ID, TaskID: task.ID, AgentRole: "worker", DataDir: t.TempDir(), WorkDir: t.TempDir()}
	assemble := func() *SessionToolset {
		t.Helper()
		set, err := AssembleSessionTools(ctx, cfg)
		check(err)
		t.Cleanup(set.Cleanup)
		return set
	}
	has := func(set *SessionToolset, name string) bool {
		return slices.ContainsFunc(set.Tools, func(t actool.CoreTool) bool { return t.Name() == name })
	}

	// Without skill binding: even explicit SessionTools cannot enable polymarket tools.
	check(s.SaveGlobalTools(ctx, "worker", 1, db.SessionTools{polymarket.MarketToolName, polymarket.PortfolioToolName, polymarket.TradeToolName}))
	set := assemble()
	if has(set, polymarket.MarketToolName) || has(set, polymarket.PortfolioToolName) || has(set, polymarket.TradeToolName) {
		t.Fatal("polymarket tools must not be assembled without polymarket skill binding")
	}

	// Link polymarket skill with default tools (nil): ONLY polymarket_market is assembled.
	check(s.SaveSkillSelection(ctx, 0, "worker", 1, []int64{pmCand.ID}))
	check(s.SaveGlobalTools(ctx, "worker", 2, nil))
	set = assemble()
	if !has(set, polymarket.MarketToolName) {
		t.Fatal("expected polymarket_market assembled by default with skill linked")
	}
	if has(set, polymarket.PortfolioToolName) || has(set, polymarket.TradeToolName) {
		t.Fatal("expected polymarket_portfolio and polymarket_trade off by default")
	}

	// Explicit selection enables exact chosen subset.
	check(s.SaveGlobalTools(ctx, "worker", 3, db.SessionTools{polymarket.MarketToolName, polymarket.PortfolioToolName}))
	set = assemble()
	if !has(set, polymarket.MarketToolName) || !has(set, polymarket.PortfolioToolName) || has(set, polymarket.TradeToolName) {
		t.Fatal("expected exact explicit subset (market + portfolio only)")
	}
}
