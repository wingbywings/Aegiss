package runtimeapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/arbfeed"
	"github.com/wingbywings/Aegiss/internal/arbitrage"
	"github.com/wingbywings/Aegiss/internal/monitor"
)

func TestMonitorToAgentExecution(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "test", "test")
	must(err)
	e, err := s.CreateExploration(ctx, p.ID, nil, "", "research", 1, 0)
	must(err)
	must(s.SetExplorationStatus(ctx, e.ID, "cancelled", "previous"))
	ext, token, err := s.CreateExtension(ctx, p.ID, "fixture", monitor.Topic)
	must(err)
	now := time.Now().UTC()
	cfg := db.TriggerConfig{Kind: "event", ExtensionID: ext.ID, Topic: monitor.Topic, MinSeconds: 5, TurboMode: true, Limits: db.ResearchLimits{Workers: 1, Concurrent: 1, Minutes: 3}}
	trigger, err := s.SaveTaskTrigger(ctx, p.ID, e.ID, cfg, now)
	must(err)
	_, err = s.SwitchTaskTrigger(ctx, p.ID, trigger.ID, trigger.Revision, true, now)
	must(err)
	api := &aegissAPI{store: s}
	mux := http.NewServeMux()
	api.registerExtensions(mux)
	httpServer := httptest.NewServer(mux)
	defer httpServer.Close()
	pub, err := monitor.NewPublisher(httpServer.URL+"/api/v1/extensions/"+itoa(ext.ID)+"/events", token)
	must(err)
	fee := int64(25000)
	pair := arbitrage.Config{PairID: "test", RulesDigest: "35208092a28740e73890c909d0c93ef06c642f40ed53a324d00940075c7d6497", KSTicker: "LOCAL", PMYes: "1", PMNo: "2", MaxAgeMS: 10000, MaxSkewMS: 1000, Quantity: 10, KSFeeMicros: &fee, PMFeeMicros: &fee}
	quote, err := arbitrage.Evaluate(pair, arbfeed.Snapshot{Sequence: 1, Books: []arbfeed.Book{
		{Venue: "kalshi", Instrument: "LOCAL", Outcome: "yes", At: now, Asks: []arbfeed.Level{{Price: 400000, Qty: 10}}},
		{Venue: "polymarket", Instrument: "2", Outcome: "no", At: now, Asks: []arbfeed.Level{{Price: 500000, Qty: 10}}},
	}}, now)
	must(err)
	event := monitor.Report(quote)
	must(pub.Send(ctx, event))
	must(pub.Send(ctx, event))
	ids, err := s.PendingExtensionFires(ctx)
	must(err)
	if len(ids) != 1 {
		t.Fatal(ids)
	}
	fire, err := s.DispatchExtensionFire(ctx, p.ID, ids[0][1], time.Now(), nil)
	must(err)
	task, err := s.GetExploration(ctx, fire.Task)
	must(err)
	if task == nil || task.RestrictedWrites || !task.TurboMode {
		t.Fatal("expected turbo agent execution", task)
	}
}
