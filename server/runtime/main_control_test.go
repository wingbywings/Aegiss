package runtimeapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func TestMainReviseAndRestartHandsWorkBackToPlanner(t *testing.T) {
	ctx, store := openRuntimeTestStore(t)
	if err := store.SetInitialPassword(ctx, []byte("fixture-password")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, "main-control", "main-control")
	if err != nil {
		t.Fatal(err)
	}
	exp, err := store.CreateExploration(ctx, project.ID, nil, "old brief", "old goal", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	achieveRuntimeExploration(t, ctx, store, exp.ID)

	live := NewLiveEngine(store, execution.Engine{Store: store, DataDir: t.TempDir()}, NewBroadcaster())
	t.Cleanup(live.Shutdown)
	api := &aegissAPI{store: store, live: live, appCtx: context.Background(), broadcaster: live.bc, dataDir: t.TempDir()}

	goal, desc := "revised goal", "revised brief"
	if _, err := api.runMainControlTool(ctx, exp.ID, "update_task", mainControlArgs{Goal: &goal}); err == nil {
		t.Fatal("achieved task accepted detail updates")
	}

	out, err := api.runMainControlTool(ctx, exp.ID, "revise_and_restart", mainControlArgs{
		Goal:        &goal,
		Description: &desc,
		Goals:       []string{"update detector guards"},
		Hints:       []string{"replan with workers"},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, _ := out.(map[string]any)
	if result["status"] != "open" || result["restarted"] != true || result["goal"] != goal {
		t.Fatalf("unexpected revise result: %#v", result)
	}
	nodes, err := store.ExplorationGraph(exp.ID).ListNodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var sawGoal, sawHint bool
	for _, n := range nodes {
		var payload map[string]any
		_ = json.Unmarshal(n.Payload, &payload)
		summary, _ := payload["summary"].(string)
		if n.Kind == db.NodeKindGoal && n.State == db.StateGoalOpen && summary == "update detector guards" {
			sawGoal = true
		}
		if n.Kind == db.NodeKindHint && summary == "replan with workers" {
			sawHint = true
		}
	}
	if !sawGoal || !sawHint {
		t.Fatalf("missing revised work: goal=%v hint=%v", sawGoal, sawHint)
	}

	if err := store.SetExplorationStatus(ctx, exp.ID, "cancelled", "stopped again"); err != nil {
		t.Fatal(err)
	}
	if _, err := api.runMainControlTool(ctx, exp.ID, "update_task", mainControlArgs{Goal: &goal}); err == nil {
		t.Fatal("cancelled task accepted detail updates")
	}
}

func TestMainReviseAndRestartPersistsConstraintsBeforeRuntime(t *testing.T) {
	ctx, store := openRuntimeTestStore(t)
	if err := store.SetInitialPassword(ctx, []byte("fixture-password")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, "main-revise-order", "main-revise-order")
	if err != nil {
		t.Fatal(err)
	}
	exp, err := store.CreateExploration(ctx, project.ID, nil, "old brief", "old goal", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	graph := store.ExplorationGraph(exp.ID)
	if _, err := graph.AddNode(ctx, db.NodeKindGoal, map[string]any{"summary": "keep queued work"}, 0, db.StateGoalOpen, "planner"); err != nil {
		t.Fatal(err)
	}
	intentID, err := graph.AddNode(ctx, db.NodeKindIntent, map[string]any{"summary": "resume later"}, 0, db.StateIntentOpen, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetExplorationStatus(ctx, exp.ID, "cancelled", "stopped"); err != nil {
		t.Fatal(err)
	}

	live := NewLiveEngine(store, execution.Engine{Store: store, DataDir: t.TempDir()}, NewBroadcaster())
	t.Cleanup(live.Shutdown)
	api := &aegissAPI{store: store, live: live, appCtx: context.Background(), broadcaster: live.bc, dataDir: t.TempDir()}
	goal := "revised goal"
	api.beforeRuntimeStart = func() {
		live.mu.Lock()
		_, running := live.runtimes[exp.ID]
		live.mu.Unlock()
		if running {
			t.Fatal("runtime started before revisions were persisted")
		}
		current, err := store.GetExploration(ctx, exp.ID)
		if err != nil || current == nil || current.Goal != goal || current.Status != "open" {
			t.Fatalf("details not persisted before runtime start: %+v %v", current, err)
		}
		intent, err := graph.GetNode(ctx, intentID)
		if err != nil || intent == nil || intent.State != db.StateIntentStopped || intent.AttemptID != 0 {
			t.Fatalf("superseded work was not retired before revision: %+v %v", intent, err)
		}
		constraints, err := graph.ListConstraints(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(constraints) != 1 || constraints[0].Mode != "deny" || constraints[0].Rule != "do not run bash" {
			t.Fatalf("constraint missing before runtime start: %+v", constraints)
		}
	}

	out, err := api.runMainControlTool(ctx, exp.ID, "revise_and_restart", mainControlArgs{
		Goal:        &goal,
		Constraints: []db.ConstraintEdit{{Mode: "deny", Rule: "do not run bash"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, _ := out.(map[string]any)
	if result["status"] != "open" || result["restarted"] != true || result["goal"] != goal {
		t.Fatalf("unexpected revise result: %#v", result)
	}
}

func TestMainAgentDefaultAssemblyIsManager(t *testing.T) {
	ctx, store := openRuntimeTestStore(t)
	if err := store.SetInitialPassword(ctx, []byte("fixture-password")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, "main-tools", "main-tools")
	if err != nil {
		t.Fatal(err)
	}
	exp, err := store.CreateExploration(ctx, project.ID, nil, "", "goal", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	api := &aegissAPI{store: store}
	extra := append(agentrt.NewToolSet(nil, "mainagent").MainAgentTools(), api.mainControlTools(exp.ID)...)
	set, err := execution.AssembleSessionTools(ctx, execution.AssemblyConfig{
		Store: store, ProjectID: project.ID, TaskID: exp.ID, AgentRole: "mainagent", WorkDir: t.TempDir(),
		ExtraTools: extra,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(set.Cleanup)
	has := func(name string) bool {
		for _, tool := range set.Tools {
			if tool.Name() == name {
				return true
			}
		}
		return false
	}
	if !has("Read") || !has("revise_and_restart") || !has("create_goal") || has("Bash") || has("Write") || has("Edit") {
		var names []string
		for _, tool := range set.Tools {
			names = append(names, tool.Name())
		}
		t.Fatalf("unexpected mainagent tools: %s", strings.Join(names, ","))
	}
}

func achieveRuntimeExploration(t *testing.T, ctx context.Context, store *db.AegissStore, expID int64) {
	t.Helper()
	graph := store.ExplorationGraph(expID)
	goalID, err := graph.AddNode(ctx, db.NodeKindGoal, map[string]any{"summary": "verify"}, 0, db.StateGoalOpen, "planner")
	if err != nil {
		t.Fatal(err)
	}
	intentID, err := graph.AddNode(ctx, db.NodeKindIntent, map[string]any{"summary": "do"}, 0, db.StateIntentOpen, "planner")
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := graph.ClaimNextIntent(ctx, "work#1")
	if err != nil || claimed == nil || claimed.ID != intentID {
		t.Fatalf("claim intent: %+v %v", claimed, err)
	}
	ctx = db.WithExecution(ctx, claimed.Revision, claimed.AttemptID)
	factID, err := graph.RecordWorkerFact(ctx, intentID, "work#1", map[string]any{"summary": "done", "confidence": "observed", "evidence": "ok.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if err := graph.SetIntentState(ctx, intentID, []string{db.StateIntentRunning}, db.StateIntentDone, "ok"); err != nil {
		t.Fatal(err)
	}
	if err := graph.ProveGoal(ctx, goalID, []int64{factID}, "verified"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetExplorationStatus(ctx, expID, "achieved", "all done"); err != nil {
		t.Fatal(err)
	}
}

func openRuntimeTestStore(t *testing.T) (context.Context, *db.AegissStore) {
	t.Helper()
	dsn := os.Getenv("AEGISS_INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("set AEGISS_INTEGRATION_DSN to run PG integration tests")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	admin := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = admin.Close() })
	name := "aegiss_rt_" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "_"))
	if len(name) > 55 {
		name = name[:55]
	}
	dbIdent := pgx.Identifier{name}.Sanitize()
	_, _ = admin.ExecContext(ctx, "DROP DATABASE IF EXISTS "+dbIdent)
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+dbIdent); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+dbIdent) })
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	store, err := db.OpenAegiss(ctx, dsn+sep+"dbname="+name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return ctx, store
}

func TestP0RuntimeRecovery(t *testing.T) {
	ctx, store := openRuntimeTestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(store.SetInitialPassword(ctx, []byte("fixture")))
	project, err := store.CreateProject(ctx, "recovery", "recovery")
	must(err)
	first, err := store.CreateExploration(ctx, project.ID, nil, "", "original", 1, 0)
	must(err)
	goal := "replacement"
	edit, err := store.ReviseExploration(ctx, first.ID, db.ExplorationEdit{Expected: first.Revision, Goal: &goal})
	must(err)
	for range 5 {
		_, err = store.CreateExploration(ctx, project.ID, nil, "", "recover", 1, 0)
		must(err)
	}
	dir := t.TempDir()
	for range 2 {
		live := NewLiveEngine(store, execution.Engine{Store: store, DataDir: dir}, NewBroadcaster())
		func() {
			defer live.Shutdown()
			if got := live.RecoverOpen(ctx); got != 6 {
				t.Fatalf("started %d", got)
			}
			if got := live.RecoverOpen(ctx); got != 0 {
				t.Fatalf("duplicate starts %d", got)
			}
			current, err := store.GetExploration(ctx, first.ID)
			must(err)
			if current.Goal != goal || current.Revision != edit.Task.Revision || current.Status != "open" {
				t.Fatal(current)
			}
		}()
	}
}

func TestP0HTTPRevisionAndConfirmation(t *testing.T) {
	ctx, s := openRuntimeTestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "proof", "proof")
	must(err)
	e, err := s.CreateExplorationWithFilesAndLocale(ctx, p.ID, nil, "", "first", 1, 0, false, nil, "en", db.Acceptance{Confirm: true})
	must(err)
	api := &aegissAPI{store: s, dataDir: t.TempDir()}
	call := func(handler http.HandlerFunc, method, body string, goal int64, status int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("id", fmt.Sprint(e.ID))
		req.SetPathValue("goal", fmt.Sprint(goal))
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != status {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	call(api.updateExploration, "PATCH", `{"revision":1,"goal":"second"}`, 0, 200)
	if !strings.Contains(call(api.updateExploration, "PATCH", `{"revision":1,"goal":"third"}`, 0, 409), `"revision":2`) {
		t.Fatal("missing current revision")
	}
	g := s.ExplorationGraph(e.ID)
	nodes, err := g.ListNodes(ctx)
	must(err)
	goal := nodes[len(nodes)-1].ID
	observe := func() int64 {
		_, err = g.AddNode(ctx, "intent", map[string]any{"summary": "check"}, 0, "open", "planner")
		must(err)
		n, err := g.ClaimNextIntent(ctx, "worker")
		must(err)
		worker := db.WithExecution(ctx, n.Revision, n.AttemptID)
		f, err := g.RecordWorkerFact(worker, n.ID, n.Owner, map[string]any{"evidence": "observation"})
		must(err)
		must(g.SetIntentState(worker, n.ID, []string{"running"}, "done", ""))
		return f
	}
	prove := func(f int64) error { return g.ProveGoal(ctx, goal, []int64{f}, "proof") }
	fact := observe()
	must(prove(fact))
	if !strings.Contains(call(api.getExplorationGraph, "GET", "", goal, 200), `"pending_confirmation"`) {
		t.Fatal("no pending proof")
	}
	decide := func(approve bool) {
		n, err := g.GetNode(ctx, goal)
		must(err)
		payload := fmt.Sprintf(`{"version":%d,"approve":%t}`, n.ContentVersion, approve)
		call(api.decideGoal, "POST", payload, goal, 200)
		call(api.decideGoal, "POST", payload, goal, 409)
	}
	decide(false)
	if prove(fact) == nil {
		t.Fatal("rejected proof replayed")
	}
	must(prove(observe()))
	decide(true)
	must(s.SetExplorationStatus(ctx, e.ID, "achieved", "ok"))
}
