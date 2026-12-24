package execution

import (
	"slices"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/kalshi"
	"github.com/wingbywings/Aegiss/skills"
)

func TestKalshiSkillGatingAndDefaultOff(t *testing.T) {
	noSkill := SessionToolCatalog("worker", nil, nil)
	byKey := map[string]SessionToolChoice{}
	for _, c := range noSkill {
		byKey[c.Key] = c
	}
	for _, name := range []string{kalshi.MarketToolName, kalshi.PortfolioToolName, kalshi.TradeToolName} {
		c, ok := byKey[name]
		if !ok {
			t.Fatalf("missing catalog entry %s", name)
		}
		if c.Unavailable != "skill" || c.RequiredSkill != skills.KalshiName || c.Group != "skill" {
			t.Fatalf("expected %s gated by skill, got %+v", name, c)
		}
	}

	withSkill := SessionToolCatalog("worker", nil, map[string]bool{skills.KalshiName: true})
	byKey = map[string]SessionToolChoice{}
	for _, c := range withSkill {
		byKey[c.Key] = c
	}
	for _, name := range []string{kalshi.MarketToolName, kalshi.PortfolioToolName, kalshi.TradeToolName} {
		if byKey[name].Unavailable != "" {
			t.Fatalf("expected %s unlocked with kalshi skill, got %+v", name, byKey[name])
		}
	}
	if byKey[kalshi.MarketToolName].DefaultOff {
		t.Fatal("kalshi_market should not be default_off")
	}
	if !byKey[kalshi.PortfolioToolName].DefaultOff || !byKey[kalshi.TradeToolName].DefaultOff {
		t.Fatal("kalshi_portfolio and kalshi_trade must be default_off")
	}

	if !SessionToolAllowed(nil, "worker", kalshi.MarketToolName) {
		t.Fatal("expected kalshi_market allowed when following defaults")
	}
	if SessionToolAllowed(nil, "worker", kalshi.PortfolioToolName) || SessionToolAllowed(nil, "worker", kalshi.TradeToolName) {
		t.Fatal("expected kalshi_portfolio and kalshi_trade denied when following defaults")
	}

	for _, role := range []string{"goals", "memory"} {
		cat := SessionToolCatalog(role, nil, map[string]bool{skills.KalshiName: true})
		for _, c := range cat {
			if c.RequiredSkill == skills.KalshiName && c.Unavailable != "role" {
				t.Fatalf("role %s should keep %s unavailable=role, got %q", role, c.Key, c.Unavailable)
			}
		}
	}

	hosts := hostToolNames(nil)
	for _, name := range []string{kalshi.MarketToolName, kalshi.PortfolioToolName, kalshi.TradeToolName} {
		if !hosts[name] {
			t.Fatalf("hostToolNames missing %s", name)
		}
	}
}

func TestKalshiAssemblyWithStore(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "KS", "ks-test")
	check(err)
	task, err := s.CreateExploration(ctx, p.ID, nil, "", "verify ks", 1, 0)
	check(err)

	list, err := s.ListSkillCandidates(ctx, 0, 100)
	check(err)
	var ksCand db.SkillCandidate
	for _, item := range list {
		if item.Manifest.Name == skills.KalshiName {
			ksCand = item
			break
		}
	}
	if ksCand.ID == 0 {
		t.Fatal("built-in kalshi skill not installed in test store")
	}
	ksCand, err = s.ReviewSkillCandidate(ctx, ksCand.ID, ksCand.ReviewRevision, ksCand.SHA256, "enabled")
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

	check(s.SaveGlobalTools(ctx, "worker", 1, db.SessionTools{kalshi.MarketToolName, kalshi.PortfolioToolName, kalshi.TradeToolName}))
	set := assemble()
	if has(set, kalshi.MarketToolName) || has(set, kalshi.PortfolioToolName) || has(set, kalshi.TradeToolName) {
		t.Fatal("kalshi tools must not be assembled without kalshi skill binding")
	}

	check(s.SaveSkillSelection(ctx, 0, "worker", 1, []int64{ksCand.ID}))
	check(s.SaveGlobalTools(ctx, "worker", 2, nil))
	set = assemble()
	if !has(set, kalshi.MarketToolName) {
		t.Fatal("expected kalshi_market assembled by default with skill linked")
	}
	if has(set, kalshi.PortfolioToolName) || has(set, kalshi.TradeToolName) {
		t.Fatal("expected kalshi_portfolio and kalshi_trade off by default")
	}

	check(s.SaveGlobalTools(ctx, "worker", 3, db.SessionTools{kalshi.MarketToolName, kalshi.PortfolioToolName}))
	set = assemble()
	if !has(set, kalshi.MarketToolName) || !has(set, kalshi.PortfolioToolName) || has(set, kalshi.TradeToolName) {
		t.Fatal("expected exact explicit subset (market + portfolio only)")
	}
}
