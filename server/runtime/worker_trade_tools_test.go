package runtimeapi

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/polymarket"
	"github.com/wingbywings/Aegiss/skills"
)

func TestWorkerTradeToolsEndpointAndExplorationDetail(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "turbo-check", "turbo-check")
	if err != nil {
		t.Fatal(err)
	}
	exp, err := s.CreateExploration(ctx, p.ID, nil, "", "trade check", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	api := &aegissAPI{store: s, dataDir: t.TempDir(), broadcaster: NewBroadcaster()}

	callTools := func() []string {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/projects/"+itoa(p.ID)+"/worker-trade-tools", nil)
		req.SetPathValue("project", itoa(p.ID))
		w := httptest.NewRecorder()
		api.getWorkerTradeTools(w, req)
		if w.Code != 200 {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var out struct {
			EnabledTradeTools []string `json:"enabled_trade_tools"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.EnabledTradeTools == nil {
			t.Fatal("expected non-nil JSON array for enabled_trade_tools")
		}
		return out.EnabledTradeTools
	}

	callDetail := func() explorationDetailResponse {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/explorations/"+itoa(exp.ID), nil)
		req.SetPathValue("id", itoa(exp.ID))
		w := httptest.NewRecorder()
		api.getExploration(w, req)
		if w.Code != 200 {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var out explorationDetailResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Default: empty slice when no trade tools are explicitly enabled.
	if got := callTools(); len(got) != 0 {
		t.Fatalf("expected empty enabled_trade_tools by default, got %v", got)
	}
	if detail := callDetail(); detail.EnabledTradeTools == nil || len(detail.EnabledTradeTools) != 0 {
		t.Fatalf("expected empty detail.EnabledTradeTools, got %+v", detail.EnabledTradeTools)
	}

	// Enable built-in polymarket skill and link to worker, but leave polymarket_trade off.
	list, err := s.ListSkillCandidates(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var pmCand db.SkillCandidate
	for _, item := range list {
		if item.Manifest.Name == skills.PolymarketName {
			pmCand = item
			break
		}
	}
	if pmCand.ID == 0 {
		t.Fatal("built-in polymarket skill not installed")
	}
	pmCand, err = s.ReviewSkillCandidate(ctx, pmCand.ID, pmCand.ReviewRevision, pmCand.SHA256, "enabled")
	if err != nil {
		t.Fatal(err)
	}
	sel, err := s.SkillSelection(ctx, p.ID, "worker")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSkillSelection(ctx, p.ID, "worker", sel.Revision, []int64{pmCand.ID}); err != nil {
		t.Fatal(err)
	}
	if got := callTools(); len(got) != 0 {
		t.Fatalf("expected empty enabled_trade_tools before checking polymarket_trade, got %v", got)
	}

	// Now explicitly enable polymarket_trade on worker global tools.
	_, rev, err := s.GlobalToolSettings(ctx, "worker")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveGlobalTools(ctx, "worker", rev, db.SessionTools{polymarket.MarketToolName, polymarket.PortfolioToolName, polymarket.TradeToolName}); err != nil {
		t.Fatal(err)
	}
	want := []string{polymarket.TradeToolName}
	if got := callTools(); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if detail := callDetail(); !slices.Equal(detail.EnabledTradeTools, want) {
		t.Fatalf("detail got %v, want %v", detail.EnabledTradeTools, want)
	} else if detail.TradeWritesBlockReason != "" {
		t.Fatalf("expected empty TradeWritesBlockReason for normal task, got %q", detail.TradeWritesBlockReason)
	}

	// Verify trade_writes_block_reason across lifted-restriction, read-only, and restricted_writes tasks.
	callDetailFor := func(taskID int64) explorationDetailResponse {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/explorations/"+itoa(taskID), nil)
		req.SetPathValue("id", itoa(taskID))
		w := httptest.NewRecorder()
		api.getExploration(w, req)
		if w.Code != 200 {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var out explorationDetailResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	liftedExp, err := s.CreateExplorationWithFilesLocaleAndTurbo(ctx, p.ID, nil, "", `本任务复制 #30，但【解除"到期前 30 分钟禁止交易"限制】，实际完成套利交易。`, 1, 0, false, nil, "zh", true)
	if err != nil {
		t.Fatal(err)
	}
	if detail := callDetailFor(liftedExp.ID); detail.TradeWritesBlockReason != "" {
		t.Fatalf("expected empty TradeWritesBlockReason for lifted restriction task, got %q", detail.TradeWritesBlockReason)
	}

	readOnlyExp, err := s.CreateExplorationWithFilesLocaleAndTurbo(ctx, p.ID, nil, "", "只读研究，不执行交易", 1, 0, false, nil, "zh", true)
	if err != nil {
		t.Fatal(err)
	}
	if detail := callDetailFor(readOnlyExp.ID); detail.TradeWritesBlockReason != "read_only_directive" {
		t.Fatalf("expected read_only_directive, got %q", detail.TradeWritesBlockReason)
	}

	restrictedExp, err := s.CreateExplorationWithFilesLocaleAndTurbo(ctx, p.ID, nil, "", "trade check", 1, 0, true, nil, "zh", false)
	if err != nil {
		t.Fatal(err)
	}
	if detail := callDetailFor(restrictedExp.ID); detail.TradeWritesBlockReason != "restricted_writes" {
		t.Fatalf("expected restricted_writes, got %q", detail.TradeWritesBlockReason)
	}
}
