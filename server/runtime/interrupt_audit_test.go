package runtimeapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
)

func TestCascadePauseAndReview(t *testing.T) {
	ctx, store := openRuntimeTestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(store.SetInitialPassword(ctx, []byte("fixture")))
	p, err := store.CreateProject(ctx, "audit", "audit")
	must(err)
	exp, err := store.CreateExplorationWithFilesAndLocale(ctx, p.ID, nil, "", "test", 2, 0, false, nil, "zh")
	must(err)
	g := store.ExplorationGraph(exp.ID)
	start := func() (*db.ExplorationNode, int64) {
		id, err := g.AddNode(ctx, "intent", map[string]any{"summary": "example"}, 0, "open", "planner")
		must(err)
		n, err := g.ClaimNextIntent(ctx, "worker")
		must(err)
		receipt, err := g.BeginReceipt(db.WithExecution(ctx, n.Revision, n.AttemptID), id, "Write")
		must(err)
		return n, receipt
	}
	peer, _ := start()
	first, id := start()
	le := &LiveEngine{store: store, bc: NewBroadcaster()}
	rt := &expRuntime{ctx: ctx}
	rt.renewExec()
	status, unsubscribe := le.bc.SubscribeStatus(expStreamKey(exp.ID))
	defer unsubscribe()
	settle := func(n *db.ExplorationNode, cause string) {
		c := db.WithExecution(ctx, n.Revision, n.AttemptID)
		if cause == "cascade_pause" {
			ac, ok := context.Cause(rt.currentExec()).(*agentrt.AbortCause)
			if !ok || ac.PauseID == "" {
				t.Fatal("missing pause ID")
			}
			c = db.WithCascadePause(c, ac.PauseID)
		}
		must(g.SetIntentStateWithCause(c, n.ID, []string{"running"}, "stopped", "", cause))
		if !le.holdUncertainPause(rt, exp.ID, cause) {
			t.Fatal("missing protective pause")
		}
	}
	settle(first, "planner_kill")
	cause, _, _, ok := agentrt.AbortReason(rt.currentExec())
	if !ok || cause != "cascade_pause" || context.Cause(rt.currentExec()) == agentrt.AbortUserPause {
		t.Fatal(cause)
	}
	settle(peer, cause)
	if len(status) != 1 {
		t.Fatal("duplicate task status", len(status))
	}
	activities, err := g.ListActivities(ctx, 0, 100)
	must(err)
	if len(activities) != 1 || activities[0].NoticeVersion != 2 {
		t.Fatal(activities)
	}
	detail := activities[0].Detail
	for _, s := range []string{"Planner", "planner_kill", "cascade_pause", "连带中断", fmt.Sprintf("执行 #%d", first.AttemptID)} {
		if !strings.Contains(detail, s) {
			t.Fatal(detail)
		}
	}
	api := &aegissAPI{store: store}
	review := func(payload string, want int) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(payload))
		req.SetPathValue("id", fmt.Sprint(exp.ID))
		req.SetPathValue("receipt", fmt.Sprint(id))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		api.reviewReceipt(rec, req)
		if rec.Code != want {
			t.Fatalf("status=%d: %s", rec.Code, rec.Body.String())
		}
	}
	review(`{"revision":1}`, 422)
	review(`{"revision":1,"applied":false}`, 200)
	review(`{"revision":1,"applied":true}`, http.StatusPreconditionFailed)
	current, err := store.GetExploration(ctx, exp.ID)
	must(err)
	if !uncertainPauseSummary(current) {
		t.Fatal("review affected pause")
	}
}
