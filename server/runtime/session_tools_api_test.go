package runtimeapi

import (
	"slices"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/kalshi"
	"github.com/wingbywings/Aegiss/internal/polymarket"
	"github.com/wingbywings/Aegiss/internal/wdk"
	"github.com/wingbywings/Aegiss/skills"
)

func TestSessionToolCatalogByRole(t *testing.T) {
	api := &aegissAPI{}
	var reference []string
	for _, tc := range []struct{ agent, allowed, denied string }{
		{"goals", "set_goals", "Bash"},
		{"mainagent", "revise_and_restart", "prove_goal"},
		{"planner", "steer_worker", "record_fact"},
		{"worker", "record_fact", "create_intent"},
		{"auto", "spawn_task", "prove_goal"},
		{"assistant", "Read", "spawn_task"},
		{"reviewer", "Read", "spawn_task"},
	} {
		catalog := execution.SessionToolCatalog(tc.agent, api.roleToolCatalog(), nil)
		var keys []string
		for _, c := range catalog {
			if slices.Contains(keys, c.Key) {
				t.Fatalf("duplicate tool %q", c.Key)
			}
			keys = append(keys, c.Key)
			if c.Key == "get_worker_trace" && !slices.Equal(c.SupportedBy, []string{"mainagent", "planner", "auto", "research_planner"}) {
				t.Fatalf("missing shared tool roles: %+v", c)
			}
			if tc.agent == "goals" && c.Unavailable == "" && c.Key != "set_constraints" && c.Key != "set_goals" {
				t.Errorf("unexpected goal tool %s", c.Key)
			}
		}
		for _, key := range []string{"set_goals", "add_constraint", "prove_goal", "record_fact", "spawn_task", "Read", "WebFetch", "web_search", "domain_knowledge", "Compress", "SearchExtraTools", "ExecuteExtraTool", polymarket.MarketToolName, polymarket.PortfolioToolName, polymarket.TradeToolName, kalshi.MarketToolName, kalshi.PortfolioToolName, kalshi.TradeToolName} {
			if !slices.Contains(keys, key) {
				t.Errorf("%s catalog missing %s", tc.agent, key)
			}
		}
		if reference == nil {
			reference = keys
		} else if !slices.Equal(reference, keys) {
			t.Errorf("inconsistent catalog for %s", tc.agent)
		}
		if validSessionTools(db.SessionTools{"Skill"}, catalog) || validSessionTools(db.SessionTools{"ExecuteExtraTool"}, catalog) || validSessionTools(db.SessionTools{"mcp:1:mcp__docs__read"}, catalog) {
			t.Fatal("automatic tool can be enabled independently")
		}
		if validSessionTools(db.SessionTools{polymarket.MarketToolName}, catalog) || validSessionTools(db.SessionTools{polymarket.PortfolioToolName}, catalog) || validSessionTools(db.SessionTools{polymarket.TradeToolName}, catalog) {
			t.Fatalf("polymarket tools must be rejected when polymarket skill is not linked (%s)", tc.agent)
		}
		if validSessionTools(db.SessionTools{kalshi.MarketToolName}, catalog) || validSessionTools(db.SessionTools{kalshi.PortfolioToolName}, catalog) || validSessionTools(db.SessionTools{kalshi.TradeToolName}, catalog) {
			t.Fatalf("kalshi tools must be rejected when kalshi skill is not linked (%s)", tc.agent)
		}
		if !validSessionTools(db.SessionTools{tc.allowed}, catalog) || validSessionTools(db.SessionTools{tc.denied}, catalog) || validSessionTools(db.SessionTools{tc.allowed, tc.allowed}, catalog) {
			t.Errorf("invalid permissions for %s", tc.agent)
		}
	}
}

func TestSessionToolCatalogPolymarketSkillGating(t *testing.T) {
	api := &aegissAPI{}
	pmEnabled := map[string]bool{skills.PolymarketName: true}

	workerCat := execution.SessionToolCatalog("worker", api.roleToolCatalog(), pmEnabled)
	byKey := map[string]execution.SessionToolChoice{}
	for _, c := range workerCat {
		byKey[c.Key] = c
	}
	for _, key := range []string{polymarket.MarketToolName, polymarket.PortfolioToolName, polymarket.TradeToolName} {
		c, ok := byKey[key]
		if !ok {
			t.Fatalf("missing %s", key)
		}
		if c.Group != "skill" || c.RequiredSkill != skills.PolymarketName {
			t.Fatalf("unexpected metadata for %s: %+v", key, c)
		}
		if c.Unavailable != "" {
			t.Fatalf("%s should be selectable when polymarket skill is linked, got unavailable=%q", key, c.Unavailable)
		}
	}
	if byKey[polymarket.MarketToolName].DefaultOff {
		t.Fatal("polymarket_market should be on by default once skill is linked")
	}
	if !byKey[polymarket.PortfolioToolName].DefaultOff || !byKey[polymarket.TradeToolName].DefaultOff {
		t.Fatal("polymarket_portfolio and polymarket_trade must be default_off")
	}
	if !validSessionTools(db.SessionTools{polymarket.MarketToolName, polymarket.PortfolioToolName, polymarket.TradeToolName}, workerCat) {
		t.Fatal("expected all three polymarket tools valid for worker with skill")
	}

	// Default selection (nil) allows market, denies portfolio and trade.
	if !execution.SessionToolAllowed(nil, "worker", polymarket.MarketToolName) {
		t.Fatal("expected polymarket_market allowed by default")
	}
	if execution.SessionToolAllowed(nil, "worker", polymarket.PortfolioToolName) || execution.SessionToolAllowed(nil, "worker", polymarket.TradeToolName) {
		t.Fatal("expected polymarket_portfolio and polymarket_trade disabled by default")
	}

	// goals role keeps unavailable="role" even with polymarket skill enabled.
	goalsCat := execution.SessionToolCatalog("goals", api.roleToolCatalog(), pmEnabled)
	for _, c := range goalsCat {
		if c.RequiredSkill == skills.PolymarketName && c.Unavailable != "role" {
			t.Fatalf("goals role should keep %s unavailable=role, got %q", c.Key, c.Unavailable)
		}
	}
}

func TestSessionToolCatalogKalshiSkillGating(t *testing.T) {
	api := &aegissAPI{}
	ksEnabled := map[string]bool{skills.KalshiName: true}

	for _, role := range []string{"assistant", "worker"} {
		cat := execution.SessionToolCatalog(role, api.roleToolCatalog(), ksEnabled)
		byKey := map[string]execution.SessionToolChoice{}
		for _, c := range cat {
			byKey[c.Key] = c
		}
		for _, key := range []string{kalshi.MarketToolName, kalshi.PortfolioToolName, kalshi.TradeToolName} {
			c, ok := byKey[key]
			if !ok {
				t.Fatalf("missing %s for role %s", key, role)
			}
			if c.Group != "skill" || c.RequiredSkill != skills.KalshiName {
				t.Fatalf("unexpected metadata for %s: %+v", key, c)
			}
			if c.Unavailable != "" {
				t.Fatalf("%s should be selectable for %s when kalshi skill is linked, got unavailable=%q", key, role, c.Unavailable)
			}
		}
		if byKey[kalshi.MarketToolName].DefaultOff {
			t.Fatalf("kalshi_market should be on by default once skill is linked (%s)", role)
		}
		if !byKey[kalshi.PortfolioToolName].DefaultOff || !byKey[kalshi.TradeToolName].DefaultOff {
			t.Fatalf("kalshi_portfolio and kalshi_trade must be default_off (%s)", role)
		}
		if !validSessionTools(db.SessionTools{kalshi.MarketToolName, kalshi.PortfolioToolName, kalshi.TradeToolName}, cat) {
			t.Fatalf("expected all three kalshi tools valid for %s with skill", role)
		}
		if !execution.SessionToolAllowed(nil, role, kalshi.MarketToolName) {
			t.Fatalf("expected kalshi_market allowed by default (%s)", role)
		}
		if execution.SessionToolAllowed(nil, role, kalshi.PortfolioToolName) || execution.SessionToolAllowed(nil, role, kalshi.TradeToolName) {
			t.Fatalf("expected kalshi_portfolio and kalshi_trade disabled by default (%s)", role)
		}
	}

	goalsCat := execution.SessionToolCatalog("goals", api.roleToolCatalog(), ksEnabled)
	for _, c := range goalsCat {
		if c.RequiredSkill == skills.KalshiName && c.Unavailable != "role" {
			t.Fatalf("goals role should keep %s unavailable=role, got %q", c.Key, c.Unavailable)
		}
	}
}

func TestLoadToolCatalogIncludesTetherWDK(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "WDK", "wdk-catalog")
	if err != nil {
		t.Fatal(err)
	}
	cands, err := s.ListSkillCandidates(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var wdkCand db.SkillCandidate
	for _, item := range cands {
		if item.Manifest.Name == skills.TetherWDKName {
			wdkCand = item
		}
	}
	if wdkCand.ID == 0 {
		t.Fatal("missing tether-wdk builtin candidate")
	}
	wdkCand, err = s.ReviewSkillCandidate(ctx, wdkCand.ID, wdkCand.ReviewRevision, wdkCand.SHA256, "enabled")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSkillSelection(ctx, 0, "worker", 1, []int64{wdkCand.ID}); err != nil {
		t.Fatal(err)
	}
	api := &aegissAPI{store: s}
	panel := sessionToolPanel{Agent: "worker"}
	api.loadToolCatalog(ctx, p.ID, &panel)
	byKey := map[string]execution.SessionToolChoice{}
	for _, c := range panel.Catalog {
		byKey[c.Key] = c
	}
	for _, key := range []string{wdk.MarketToolName, wdk.PortfolioToolName, wdk.TradeToolName, wdk.WalletToolName} {
		c, ok := byKey[key]
		if !ok || c.Unavailable != "" {
			t.Fatalf("expected %s available via loadToolCatalog, got %+v (ok=%v)", key, c, ok)
		}
	}
	if !validSessionTools(db.SessionTools{wdk.PortfolioToolName, wdk.TradeToolName}, panel.Catalog) {
		t.Fatal("expected wdk_portfolio and wdk_trade valid for worker with tether-wdk")
	}
	// Domain skill allowlist ceiling must disable WDK tools in loadToolCatalog.
	policy, err := s.ProjectSkillPolicy(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Allowed = []string{}
	if err := s.SaveProjectSkillPolicy(ctx, p.ID, policy); err != nil {
		t.Fatal(err)
	}
	restricted := sessionToolPanel{Agent: "worker"}
	api.loadToolCatalog(ctx, p.ID, &restricted)
	for _, c := range restricted.Catalog {
		if c.RequiredSkill == skills.TetherWDKName && c.Unavailable != "skill" {
			t.Fatalf("expected %s unavailable=skill under empty allowlist, got %+v", c.Key, c)
		}
	}
}
