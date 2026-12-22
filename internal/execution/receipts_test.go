package execution

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/toolguard"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
	"github.com/wingbywings/Aegiss/internal/webfetch"
)

func TestP0ToolReceiptDelivery(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "receipts", "receipts")
	must(err)
	doc, err := s.PublishDomainArtifact(ctx, p.ID, db.DomainArtifact{Name: "Prices", Path: "prices.txt"}, []byte("v1"))
	must(err)
	e, err := s.CreateExplorationWithFilesAndLocale(ctx, p.ID, nil, "", "write report", 1, 0, false, nil, "en", db.Acceptance{File: "out.txt", ArtifactID: doc.ID, Confirm: true})
	must(err)
	g := s.ExplorationGraph(e.ID)
	nodes, err := g.ListNodes(ctx)
	must(err)
	goal := nodes[len(nodes)-1].ID
	intent, err := g.AddNode(ctx, "intent", map[string]any{"summary": "write report"}, 0, "open", "planner")
	must(err)
	n, err := g.ClaimNextIntent(ctx, "worker")
	must(err)
	dir := t.TempDir()
	parent := filepath.Join(dir, "explorations")
	root := filepath.Join(parent, fmt.Sprint(e.ID))
	must(os.MkdirAll(root, 0700))
	ctx = db.WithExecution(db.WithReportDirectory(ctx, parent), n.Revision, n.AttemptID)
	set, err := AssembleSessionTools(ctx, AssemblyConfig{Store: s, DataDir: dir, WorkDir: root, AgentRole: "worker", TaskID: e.ID, ProjectID: p.ID, IntentID: intent})
	must(err)
	defer set.Cleanup()
	result := callSession(t, ctx, set, root, "Write", map[string]any{"file_path": "out.txt", "content": "verified"})
	if result.IsError || !strings.Contains(result.Flatten(), "receipt_id=") {
		t.Fatal(result.Flatten())
	}
	result = callSession(t, ctx, set, root, "domain_library", map[string]any{"id": doc.ID})
	if result.IsError || !strings.Contains(result.Flatten(), "receipt_id") {
		t.Fatal(result.Flatten())
	}
	receipts, err := g.Receipts(ctx, 0)
	must(err)
	if len(receipts) != 2 || receipts[0].State != "ok" || receipts[1].Digest != toolreceipt.Hash([]byte("verified")) {
		t.Fatal(receipts)
	}
	record := func(ids ...int64) int64 {
		payload := map[string]any{"evidence": "result", "receipts": receipts}
		if len(ids) > 0 {
			payload["receipt_ids"] = ids
		}
		f, err := g.RecordWorkerFact(ctx, intent, "worker", payload)
		must(err)
		return f
	}
	fake := record()
	partial := record(receipts[0].ID)
	f := record(receipts[0].ID, receipts[1].ID)
	must(g.SetIntentState(ctx, intent, []string{"running"}, "done", ""))
	prove := func(f int64) error { return g.ProveGoal(ctx, goal, []int64{f}, "report delivered") }
	if prove(fake) == nil || prove(partial) == nil {
		t.Fatal("forged or incomplete evidence accepted")
	}
	must(prove(f))
	if prove(f) == nil {
		t.Fatal("pending decision overwritten")
	}
	waiting, err := g.WaitingForConfirmation(ctx)
	must(err)
	if !waiting {
		t.Fatal("planner should wait")
	}
	finish := func() error { return s.SetExplorationStatus(ctx, e.ID, "achieved", "done") }
	if finish() == nil {
		t.Fatal("human confirmation skipped")
	}
	pending, err := g.GetNode(ctx, goal)
	must(err)
	if g.DecideGoal(ctx, goal, pending.ContentVersion-1, true) == nil {
		t.Fatal("stale decision")
	}
	must(g.DecideGoal(ctx, goal, pending.ContentVersion, true))
	write := func(data string) { must(os.WriteFile(filepath.Join(root, "out.txt"), []byte(data), 0600)) }
	write("changed")
	if finish() == nil {
		t.Fatal("changed after proof")
	}
	write("verified")
	must(finish())
	write("edited")
	name, data, err := g.Delivery(ctx, goal, f)
	must(err)
	if name != "out.txt" || string(data) != "verified" {
		t.Fatal("snapshot changed")
	}
}

func TestP0CommandAndSourceReceipts(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "commands", "commands")
	must(err)
	t.Setenv("AEGISS_WEBFETCH_ALLOW_PRIVATE", "1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		fmt.Fprint(w, "fixture")
	}))
	defer server.Close()
	e, err := s.CreateExplorationWithFilesAndLocale(ctx, p.ID, nil, "", "check source", 1, 0, false, nil, "en", db.Acceptance{Command: "exit 0", URL: server.URL + "/final"})
	must(err)
	g := s.ExplorationGraph(e.ID)
	nodes, err := g.ListNodes(ctx)
	must(err)
	goal := nodes[len(nodes)-1].ID
	intent, err := g.AddNode(ctx, "intent", map[string]any{"summary": "verify"}, 0, "open", "planner")
	must(err)
	claim, err := g.ClaimNextIntent(ctx, "worker")
	must(err)
	ctx = db.WithExecution(ctx, claim.Revision, claim.AttemptID)
	call := func(tool actool.CoreTool, input map[string]string) db.ExecutionReceipt {
		t.Helper()
		raw, err := json.Marshal(input)
		must(err)
		result, err := (receiptTool{CoreTool: tool, graph: g, intent: intent}).Call(ctx, raw, &actool.ToolContext{WorkingDir: t.TempDir()})
		must(err)
		rs, err := g.Receipts(ctx, 0)
		must(err)
		if len(rs) == 0 || !strings.Contains(result.Flatten(), "receipt_id=") {
			t.Fatal(result.Flatten())
		}
		return rs[0]
	}
	bad := call(toolguard.NewBash(), map[string]string{"command": "exit 7"})
	if bad.State != "failed" || bad.ExitCode == nil || *bad.ExitCode != 7 {
		t.Fatal(bad)
	}
	record := func(ids ...int64) (int64, error) {
		return g.RecordWorkerFact(ctx, intent, "worker", map[string]any{"evidence": "verified", "receipt_ids": ids})
	}
	if _, err = record(bad.ID); err == nil {
		t.Fatal("failed command cited as success")
	}
	good := call(toolguard.NewBash(), map[string]string{"command": "exit 0"})
	if good.State != "ok" || good.Target != toolreceipt.Hash([]byte("exit 0")) {
		t.Fatal(good)
	}
	fetch := call(webfetch.New(actool.WebFetchConfig{}), map[string]string{"url": server.URL + "/start?private=value"})
	final, err := url.Parse(server.URL + "/final")
	must(err)
	start, err := url.Parse(server.URL + "/start?private=value")
	must(err)
	if fetch.State != "ok" || fetch.Target != toolreceipt.URLTarget(final) || fetch.RequestTarget != toolreceipt.URLTarget(start) || strings.Contains(fetch.Target, "final") {
		t.Fatal(fetch)
	}
	other, err := s.CreateExploration(ctx, p.ID, nil, "", "other", 1, 0)
	must(err)
	og := s.ExplorationGraph(other.ID)
	oid, err := og.AddNode(ctx, "intent", map[string]any{"summary": "other"}, 0, "open", "planner")
	must(err)
	on, err := og.ClaimNextIntent(ctx, "worker")
	must(err)
	if _, err = og.RecordWorkerFact(db.WithExecution(ctx, on.Revision, on.AttemptID), oid, "worker", map[string]any{"evidence": "claimed", "receipt_ids": []int64{good.ID}}); err == nil {
		t.Fatal("cross-task receipt")
	}
	partial, err := record(fetch.ID)
	must(err)
	full, err := record(fetch.ID, good.ID)
	must(err)
	must(g.SetIntentState(ctx, intent, []string{"running"}, "done", ""))
	if g.ProveGoal(ctx, goal, []int64{partial}, "ok") == nil {
		t.Fatal("missing command")
	}
	must(g.ProveGoal(ctx, goal, []int64{full}, "ok"))
	must(s.SetExplorationStatus(ctx, e.ID, "achieved", "done"))
}
