package runstore

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestExplorationSettlementAndControls(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetInitialPassword(ctx, []byte("test-hash")))
	p, err := s.CreateProject(ctx, "proof", fmtUniqueKey("proof"))
	must(err)
	exp, err := s.CreateExploration(ctx, p.ID, nil, "", "goal", 2, 0)
	must(err)
	es := s.ExplorationGraph(exp.ID)
	add := func(kind, state string) int64 {
		id, err := es.AddNode(ctx, kind, map[string]any{"summary": "example"}, 0, state, "test")
		must(err)
		return id
	}
	premature := func() {
		t.Helper()
		if s.SetExplorationStatus(ctx, exp.ID, "achieved", "early") == nil {
			t.Fatal("premature completion")
		}
	}
	premature()
	g := add("goal", "open")
	producer := add("intent", "done")
	f, err := es.AddNode(ctx, "fact", map[string]any{"summary": "example", "evidence": "output.txt"}, 0, "confirmed", "test")
	must(err)
	must(es.Link(ctx, producer, f, RelYields))
	must(es.UpdateGoalState(ctx, g, "met", "unproven"))
	premature()
	root, err := es.OriginFactID(ctx)
	must(err)
	must(es.Link(ctx, root, g, RelProves))
	premature()
	must(es.ProveGoal(ctx, g, []int64{f}, "replaces the invalid original request link"))
	g2 := add("goal", "open")
	premature()
	id := add("intent", "open")
	must(s.SetExplorationStatus(ctx, exp.ID, "paused", ""))
	must(s.ResizeExploration(ctx, exp.ID, 4))
	if n, err := es.ClaimNextIntent(ctx, "work#1"); err != nil || n != nil {
		t.Fatalf("claimed while paused: %v %v", n, err)
	}
	must(s.SetExplorationStatus(ctx, exp.ID, "open", ""))
	claimed, err := es.ClaimNextIntent(ctx, "work#2")
	must(err)
	if claimed == nil || claimed.ID != id {
		t.Fatal("did not resume")
	}
	must(es.SetIntentState(WithExecution(ctx, claimed.Revision, claimed.AttemptID), id, []string{"running"}, "exhausted", "max_turns"))
	n, err := es.GetNode(ctx, id)
	must(err)
	if n.BlockedReason != "max_turns" {
		t.Fatal(n)
	}
	add("intent", "blocked")
	add("intent", "blocked")
	list, err := s.ListExplorations(ctx, p.ID)
	must(err)
	if len(list) != 1 || list[0].BlockedIntents != 2 || list[0].ExhaustedIntents != 1 || list[0].Blocked != 3 {
		t.Fatalf("unexpected intent counts: %+v", list)
	}
	requeued, err := es.RequeueBlockedIntents(ctx)
	must(err)
	if requeued != 2 {
		t.Fatalf("requeued %d blocked intents", requeued)
	}
	must(es.Link(ctx, f, g2, RelProves))
	must(es.UpdateGoalState(ctx, g2, "met", "verified"))
	must(s.SetExplorationStatus(ctx, exp.ID, "achieved", "verified"))
	current, err := s.GetExploration(ctx, exp.ID)
	must(err)
	if current.MaxWorkers != 4 || current.Met != 2 || current.Goals != 2 || current.Status != "achieved" ||
		current.BlockedIntents != 0 || current.ExhaustedIntents != 1 || current.Blocked != 1 {
		t.Fatal(current)
	}
	if s.SetExplorationStatus(ctx, exp.ID, "open", "") == nil {
		t.Fatal("resurrected terminal exploration")
	}
	if _, err := es.AddNode(ctx, "goal", map[string]any{"summary": "late"}, 0, "open", "user"); err == nil {
		t.Fatal("new goal after completion")
	}
}

func TestReviewRequiresSeparateCompletedIntent(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := OpenAegiss(ctx, dsn)
	must(err)
	defer s.Close()
	must(s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "review", "fixture")
	must(err)
	exp, err := s.CreateExploration(ctx, p.ID, nil, "", "Review delivery", 1, 0)
	must(err)
	es := s.ExplorationGraph(exp.ID)
	goal, err := es.AddNode(ctx, "goal", map[string]any{"summary": "check patch", "acceptance": Acceptance{Review: true}}, 0, "open", "planner")
	must(err)
	dispatch := func(payload map[string]any) int64 {
		t.Helper()
		id, err := es.AddNode(ctx, "intent", payload, 0, "open", "planner")
		must(err)
		n, err := es.ClaimNextIntent(ctx, "work#1")
		must(err)
		if n == nil || n.ID != id {
			t.Fatal("missing intent")
		}
		ctx = WithExecution(ctx, n.Revision, n.AttemptID)
		return id
	}
	original := dispatch(map[string]any{"summary": "implement"})
	fact := map[string]any{"summary": "changed", "confidence": "observed", "evidence": "patch SHA and test.log"}
	if _, err := es.RecordWorkerFact(ctx, original, "work#2", fact); err == nil {
		t.Fatal("spoofed worker")
	}
	first, err := es.RecordWorkerFact(ctx, original, "work#1", fact)
	must(err)
	prove := func(ids ...int64) error { return es.ProveGoal(ctx, goal, ids, "verified") }
	if prove(first) == nil {
		t.Fatal("unfinished worker")
	}
	must(es.SetIntentState(ctx, original, []string{"running"}, "done", "ok"))
	if prove(first) == nil {
		t.Fatal("mandatory review never dispatched")
	}
	for _, outcome := range []string{"failed", "blocked", "passed"} {
		spec := map[string]any{"summary": "verify", "review_goal_id": goal, "review_of": first}
		check := dispatch(spec)
		if _, err := es.AddNode(ctx, "intent", spec, 0, "open", "planner"); err == nil {
			t.Fatal("duplicate pending review")
		}
		result, err := es.RecordWorkerFact(ctx, check, "work#1", map[string]any{"review_of": first, "review_result": outcome, "confidence": "observed", "evidence": "verification.log"})
		must(err)
		if prove(first) == nil || prove(first, result) == nil {
			t.Fatal("pending review bypass")
		}
		must(es.SetIntentState(ctx, check, []string{"running"}, "done", outcome))
		if prove(result) == nil || prove(first) == nil {
			t.Fatal("partial proof accepted")
		}
		if outcome != "passed" {
			if prove(first, result) == nil {
				t.Fatal("failed review accepted")
			}
			continue
		}
		must(prove(first, result))
	}
	must(s.SetExplorationStatus(ctx, exp.ID, "achieved", "review passed"))
}

func TestRestartTerminatedExploration(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := OpenAegiss(ctx, dsn)
	must(err)
	defer s.Close()
	must(s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "restart", fmtUniqueKey("restart"))
	must(err)

	if _, err := s.RestartExploration(ctx, 999999); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing exploration got %v, want sql.ErrNoRows", err)
	}

	expiredDeadline := time.Now().Add(-time.Minute).Unix()
	cancelledExp, err := s.CreateExploration(ctx, p.ID, nil, "", "cancelled goal", 2, 0)
	must(err)
	es := s.ExplorationGraph(cancelledExp.ID)
	goalID, err := es.AddNode(ctx, NodeKindGoal, map[string]any{"summary": "done goal"}, 0, StateGoalOpen, "planner")
	must(err)
	must(es.UpdateGoalState(ctx, goalID, StateGoalMet, "verified earlier"))
	_, err = s.pool.ExecContext(ctx, "UPDATE public.explorations SET deadline_unix=$1 WHERE id=$2", expiredDeadline, cancelledExp.ID)
	must(err)

	if _, err := s.RestartExploration(ctx, cancelledExp.ID); !errors.Is(err, ErrAegissStale) {
		t.Fatalf("open restart got %v, want ErrAegissStale", err)
	}
	must(s.SetExplorationStatus(ctx, cancelledExp.ID, "paused", ""))
	if _, err := s.RestartExploration(ctx, cancelledExp.ID); !errors.Is(err, ErrAegissStale) {
		t.Fatalf("paused restart got %v, want ErrAegissStale", err)
	}
	must(s.SetExplorationStatus(ctx, cancelledExp.ID, "cancelled", "Task was cancelled by operator."))

	restartedRes, err := s.RestartExploration(ctx, cancelledExp.ID)
	must(err)
	restarted := restartedRes.Exploration
	if restartedRes.PreviousStatus != "cancelled" || !restartedRes.HasPendingWork ||
		restarted.Status != "open" || restarted.Summary != "" || restarted.DeadlineUnix != 0 || restarted.Met != 1 {
		t.Fatalf("unexpected restarted cancelled exploration: %+v (%+v)", restartedRes, restarted)
	}
	newGoal, err := es.AddNode(ctx, NodeKindGoal, map[string]any{"summary": "follow-up"}, 0, StateGoalOpen, "user")
	must(err)
	newIntent, err := es.AddNode(ctx, NodeKindIntent, map[string]any{"summary": "run follow-up"}, 0, StateIntentOpen, "planner")
	must(err)
	if newGoal == 0 || newIntent == 0 {
		t.Fatal("expected goal and intent creation after restart")
	}

	futureDeadline := time.Now().Add(time.Hour).Unix()
	failedExp, err := s.CreateExploration(ctx, p.ID, nil, "", "failed goal", 2, futureDeadline)
	must(err)
	must(s.SetExplorationStatus(ctx, failedExp.ID, "failed", "upstream failure"))
	restartedFailedRes, err := s.RestartExploration(ctx, failedExp.ID)
	must(err)
	restartedFailed := restartedFailedRes.Exploration
	if restartedFailedRes.PreviousStatus != "failed" || !restartedFailedRes.HasPendingWork ||
		restartedFailed.Status != "open" || restartedFailed.Summary != "" || restartedFailed.DeadlineUnix != futureDeadline {
		t.Fatalf("unexpected restarted failed exploration: %+v (%+v)", restartedFailedRes, restartedFailed)
	}

	achievedExp, err := s.CreateExploration(ctx, p.ID, nil, "", "achieved goal", 1, 0)
	must(err)
	achievedGraph := s.ExplorationGraph(achievedExp.ID)
	g, err := achievedGraph.AddNode(ctx, NodeKindGoal, map[string]any{"summary": "verify"}, 0, StateGoalOpen, "planner")
	must(err)
	w, err := achievedGraph.AddNode(ctx, NodeKindIntent, map[string]any{"summary": "do"}, 0, StateIntentOpen, "planner")
	must(err)
	claimed, err := achievedGraph.ClaimNextIntent(ctx, "work#1")
	must(err)
	if claimed == nil || claimed.ID != w {
		t.Fatal("missing claimed intent")
	}
	ctx = WithExecution(ctx, claimed.Revision, claimed.AttemptID)
	f, err := achievedGraph.RecordWorkerFact(ctx, w, "work#1", map[string]any{"summary": "done", "confidence": "observed", "evidence": "ok.txt"})
	must(err)
	must(achievedGraph.SetIntentState(ctx, w, []string{StateIntentRunning}, StateIntentDone, "ok"))
	must(achievedGraph.ProveGoal(ctx, g, []int64{f}, "verified"))
	must(s.SetExplorationStatus(ctx, achievedExp.ID, "achieved", "all done"))

	restartedAchievedRes, err := s.RestartExploration(ctx, achievedExp.ID)
	must(err)
	restartedAchieved := restartedAchievedRes.Exploration
	if restartedAchievedRes.PreviousStatus != "achieved" || restartedAchievedRes.HasPendingWork ||
		restartedAchieved.Status != "open" || restartedAchieved.Summary != "" {
		t.Fatalf("unexpected restarted achieved exploration: %+v (%+v)", restartedAchievedRes, restartedAchieved)
	}

	gExtra, err := achievedGraph.AddNode(ctx, NodeKindGoal, map[string]any{"summary": "extra deliverable"}, 0, StateGoalOpen, "user")
	must(err)
	wExtra, err := achievedGraph.AddNode(ctx, NodeKindIntent, map[string]any{"summary": "deliver extra"}, 0, StateIntentOpen, "planner")
	must(err)
	claimedExtra, err := achievedGraph.ClaimNextIntent(ctx, "work#1")
	must(err)
	if claimedExtra == nil || claimedExtra.ID != wExtra {
		t.Fatal("missing follow-up claimed intent")
	}
	ctx = WithExecution(ctx, claimedExtra.Revision, claimedExtra.AttemptID)
	fExtra, err := achievedGraph.RecordWorkerFact(ctx, wExtra, "work#1", map[string]any{"summary": "extra done", "confidence": "observed", "evidence": "extra.txt"})
	must(err)
	must(achievedGraph.SetIntentState(ctx, wExtra, []string{StateIntentRunning}, StateIntentDone, "ok"))
	must(achievedGraph.ProveGoal(ctx, gExtra, []int64{fExtra}, "extra verified"))
	must(s.SetExplorationStatus(ctx, achievedExp.ID, "achieved", "all done again"))

	// A hint added after completion should surface as pending work on restart.
	if _, err := achievedGraph.AddNode(ctx, NodeKindHint, map[string]any{"summary": "please re-check output"}, 0, "active", "user"); err != nil {
		t.Fatal(err)
	}
	restartedWithHint, err := s.RestartExploration(ctx, achievedExp.ID)
	must(err)
	if restartedWithHint.PreviousStatus != "achieved" || !restartedWithHint.HasPendingWork || restartedWithHint.Exploration.Status != "open" {
		t.Fatalf("expected pending work for post-completion hint: %+v", restartedWithHint)
	}

	nextGoal, nextDesc := "revised goal", "revised description"
	if _, err := s.UpdateExplorationDetails(ctx, achievedExp.ID, &nextGoal, &nextDesc); err != nil {
		t.Fatal(err)
	}
	updated, err := s.GetExploration(ctx, achievedExp.ID)
	must(err)
	if updated.Goal != nextGoal || updated.Description != nextDesc {
		t.Fatalf("details not updated: %+v", updated)
	}
	desc, goal, err := achievedGraph.Root(ctx)
	must(err)
	if goal != nextGoal || desc != nextDesc {
		t.Fatalf("root details = %q %q", goal, desc)
	}
	if s.SetExplorationStatus(ctx, achievedExp.ID, "achieved", "closed") == nil {
		t.Fatal("stale evidence accepted")
	}
	must(s.SetExplorationStatus(ctx, achievedExp.ID, "cancelled", "closed"))
	if _, err := s.UpdateExplorationDetails(ctx, achievedExp.ID, &nextGoal, nil); !errors.Is(err, ErrAegissStale) {
		t.Fatalf("closed update = %v", err)
	}
}
