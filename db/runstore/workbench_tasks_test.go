package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func achieveTestRun(t *testing.T, s *AegissStore, ctx context.Context, expID int64, summary string) (goalID, factID int64, rev int64) {
	t.Helper()
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT revision FROM public.explorations WHERE id=$1`, expID).Scan(&rev))
	ctx = WithExecution(ctx, rev, 0)
	g := s.ExplorationGraph(expID)
	var err error
	goalID, err = g.AddNode(ctx, NodeKindGoal, map[string]any{"summary": "complete run"}, 1, "open", "system")
	requireP0(t, err)
	intentID, err := g.AddNode(ctx, NodeKindIntent, map[string]any{"summary": "execute"}, 1, "running", "planner")
	requireP0(t, err)
	requireP0(t, g.Link(ctx, goalID, intentID, RelSpawns))
	var attemptID int64
	requireP0(t, s.pool.QueryRowContext(ctx, `INSERT INTO public.exploration_attempts(exploration_id,revision,intent_id,owner,state) VALUES($1,$2,$3,'w1','done') RETURNING id`, expID, rev, intentID).Scan(&attemptID))
	_, err = s.pool.ExecContext(ctx, `UPDATE public.exploration_nodes SET state='done',owner='w1',attempt_id=$2 WHERE id=$1`, intentID, attemptID)
	requireP0(t, err)
	factID, err = g.AddNode(ctx, NodeKindFact, map[string]any{"summary": "verified", "evidence": "live check", "confidence": "observed"}, 0, "confirmed", "w1")
	requireP0(t, err)
	_, err = s.pool.ExecContext(ctx, `UPDATE public.exploration_nodes SET attempt_id=$2 WHERE id=$1`, factID, attemptID)
	requireP0(t, err)
	requireP0(t, g.Link(ctx, intentID, factID, RelYields))
	requireP0(t, g.ProveGoal(ctx, goalID, []int64{factID}, "ok"))
	requireP0(t, s.SetExplorationStatus(ctx, expID, "achieved", summary))
	return goalID, factID, rev
}

func recordTestDelivery(t *testing.T, s *AegissStore, ctx context.Context, expID, rev, goalID, factID int64, name string, body []byte) {
	t.Helper()
	sum := sha256.Sum256(body)
	_, err := s.pool.ExecContext(ctx, `INSERT INTO public.exploration_deliveries(exploration_id,revision,goal_id,fact_id,name,digest,content) VALUES($1,$2,$3,$4,$5,$6,$7)`, expID, rev, goalID, factID, name, hex.EncodeToString(sum[:]), body)
	requireP0(t, err)
}

func TestWorkbenchTaskProjection(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	other, err := s.CreateProject(ctx, "other", "other")
	requireP0(t, err)
	check := Acceptance{File: "result.txt", Confirm: true}
	ordinary, err := s.CreateExplorationWithPolicy(ctx, project, nil, "Single", "goal", 1, 0, true, nil, "", true, true, check)
	requireP0(t, err)

	// Ensure each entry point also works on a read-only connection.
	s.pool.SetMaxOpenConns(1)
	_, err = s.pool.ExecContext(ctx, "SET default_transaction_read_only=on")
	requireP0(t, err)
	t.Cleanup(func() { _, _ = s.pool.ExecContext(ctx, "RESET default_transaction_read_only") })
	reactKey := fmt.Sprintf("react:%d", ordinary.ID)
	tasks, err := s.WorkbenchTasks(ctx, project)
	requireP0(t, err)
	if len(tasks) != 1 || tasks[0].ProjectID != project || tasks[0].Key != reactKey {
		t.Fatal(tasks)
	}
	item, err := s.WorkbenchTask(ctx, project, reactKey)
	requireP0(t, err)
	if item.Kind != "react" || item.Title != "Single" || item.ExecutionCount != 1 || len(item.Triggers) != 1 || item.Triggers[0].Type != "manual" {
		t.Fatal(item)
	}
	run := item.LatestExecution
	if run == nil || run.Key != fmt.Sprintf("exp:%d", ordinary.ID) || run.TaskKey != reactKey || run.Status != "paused" || run.AcceptanceConfig == nil || *run.AcceptanceConfig != check || !run.TurboMode || !run.RestrictedWrites {
		t.Fatal(run)
	}
	for _, v := range []struct {
		project int64
		key     string
	}{
		{other.ID, reactKey}, {project, ""}, {project, "invalid"}, {project, "research:1"},
	} {
		if _, err = s.WorkbenchTask(ctx, v.project, v.key); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(v, err)
		}
		if _, err = s.WorkbenchExecutions(ctx, v.project, v.key); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(v, err)
		}
	}
}

func TestContinuousTriggerLifecycleAndHandoff(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	now := time.Now().UTC()

	root, err := s.CreateExploration(ctx, p, nil, "track target", "monitor arb spread", 2, 0)
	requireP0(t, err)

	cfg := TriggerConfig{
		Kind:            "continuous",
		CooldownSeconds: 0,
		MaxRuns:         2,
		WorkspaceMode:   WorkspaceModeInherit,
		Carryover:       true,
		Schedule:        testSchedulePlanConfig().Schedule,
		Limits:          testSchedulePlanConfig().Limits,
	}
	cfg.Schedule.At = ""
	cfg.Schedule.Weekdays = nil

	tr, err := s.SaveTaskTrigger(ctx, p, root.ID, cfg, now)
	requireP0(t, err)
	if tr.Enabled || tr.Next != nil {
		t.Fatalf("new continuous trigger should start paused: %+v", tr)
	}
	tr, err = s.SwitchTaskTrigger(ctx, p, tr.ID, tr.Revision, true, now)
	requireP0(t, err)
	if !tr.Enabled || tr.Next != nil {
		t.Fatalf("active root should defer next_slot until achieved: %+v", tr)
	}

	err = s.SaveExplorationHandoff(ctx, root.ID, TaskHandoff{
		ProgressSummary: "found candidate pair A",
		PersistentState: json.RawMessage(`{"pairs":["A"],"profit":0.03}`),
		NextActions:     "verify liquidity on pair A",
		GoalFulfilled:   false,
	})
	requireP0(t, err)

	g1, f1, r1 := achieveTestRun(t, s, ctx, root.ID, "run 1 done")
	recordTestDelivery(t, s, ctx, root.ID, r1, g1, f1, "report.md", []byte("delivery-v1\n"))

	due, err := s.DueTaskTriggers(ctx, time.Now().Add(time.Second))
	requireP0(t, err)
	if len(due) != 1 || due[0][1] != tr.ID {
		t.Fatalf("expected continuous trigger due, got %v", due)
	}

	copyCalled := false
	var copiedFrom, copiedTo int64
	batch := &TaskFileBatch{
		InheritWorkspace: func(src, dst int64) ([]string, error) {
			copyCalled = true
			copiedFrom, copiedTo = src, dst
			return []string{"ledger.json"}, nil
		},
	}
	fire, err := s.DispatchTaskTriggerWithNote(ctx, p, tr.ID, 0, "", "focus on pair A", time.Now().Add(time.Second), batch)
	requireP0(t, err)
	if fire.State != "started" || fire.Task == root.ID || fire.InPlace || fire.Revision != 1 {
		t.Fatalf("expected follow-up on a new task from root=%d, got %+v", root.ID, fire)
	}
	if !copyCalled || copiedFrom != root.ID || copiedTo != fire.Task {
		t.Fatalf("expected workspace inherit %d -> %d, copyCalled=%v from=%d to=%d", root.ID, fire.Task, copyCalled, copiedFrom, copiedTo)
	}

	rootAfter, err := s.GetExploration(ctx, root.ID)
	requireP0(t, err)
	if rootAfter.Revision != 1 || rootAfter.Description != "track target" || rootAfter.RunOrdinal != 1 || rootAfter.ExecutionCount != 2 {
		t.Fatalf("expected root to stay on revision 1 as run 1, got %+v", rootAfter)
	}
	run2, err := s.GetExploration(ctx, fire.Task)
	requireP0(t, err)
	if run2.Revision != 1 || run2.RunOrdinal != 2 || run2.RootID != root.ID || !strings.Contains(run2.Description, "found candidate pair A") || !strings.Contains(run2.Description, "focus on pair A") {
		t.Fatalf("expected new child run with inherited context, got %+v", run2)
	}

	chargeID, err := s.ReserveResearchCall(ctx, fire.Task, "test-model", ModelPricing{}, 100, 100, false)
	requireP0(t, err)
	var chargedFire int64
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT fire_id FROM public.research_call_charges WHERE id=$1`, chargeID).Scan(&chargedFire))
	if chargedFire != fire.ID {
		t.Fatalf("expected charge bound to fire %d, got %d", fire.ID, chargedFire)
	}

	wbTask, err := s.WorkbenchTask(ctx, p, fmt.Sprintf("react:%d", root.ID))
	requireP0(t, err)
	if wbTask.ExecutionCount != 2 {
		t.Fatalf("expected ExecutionCount=2, got %d", wbTask.ExecutionCount)
	}
	execs, err := s.WorkbenchExecutions(ctx, p, fmt.Sprintf("react:%d", root.ID))
	requireP0(t, err)
	if len(execs) != 2 || execs[0].Ordinal != 2 || execs[0].ExplorationID == nil || *execs[0].ExplorationID != fire.Task || execs[1].Ordinal != 1 || execs[1].ExplorationID == nil || *execs[1].ExplorationID != root.ID {
		t.Fatalf("unexpected workbench executions: %+v", execs)
	}

	g2, f2, r2 := achieveTestRun(t, s, ctx, fire.Task, "run 2 done")
	recordTestDelivery(t, s, ctx, fire.Task, r2, g2, f2, "report.md", []byte("delivery-v2\n"))

	var stillEnabled bool
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT enabled FROM public.workbench_triggers WHERE id=$1`, tr.ID).Scan(&stillEnabled))
	if stillEnabled {
		t.Fatal("expected continuous trigger to stop after max_runs=2")
	}

	diff, err := s.ExecutionDiffBySpec(ctx, p, fmt.Sprintf("react:%d", root.ID), fmt.Sprintf("%d:1", root.ID), fmt.Sprintf("%d:1", fire.Task))
	requireP0(t, err)
	if !strings.Contains(diff, "run 1 done") || !strings.Contains(diff, "run 2 done") || !strings.Contains(diff, "delivery-v1") || !strings.Contains(diff, "delivery-v2") {
		t.Fatalf("expected diff to compare revisions and deliveries, got: %s", diff)
	}

	hooks := DeletionHooks{
		Stop:  func(DeletionScope) error { return nil },
		Stage: func(DeletionScope) error { return nil },
	}
	requireP0(t, s.DeleteExploration(ctx, fire.Task, hooks))
	requireP0(t, s.DeleteExploration(ctx, root.ID, hooks))
}

func TestContinuousInPlaceThreeRunsAndCleanMix(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	now := time.Now().UTC()

	root, err := s.CreateExploration(ctx, p, nil, "base desc", "long running goal", 2, 0)
	requireP0(t, err)
	achieveTestRun(t, s, ctx, root.ID, "r1 summary")

	inPlaceCfg := TriggerConfig{
		Kind:          "manual",
		WorkspaceMode: WorkspaceModeInPlace,
		Carryover:     true,
		Limits:        testSchedulePlanConfig().Limits,
	}
	inPlaceCfg.Schedule.At = ""
	inPlaceCfg.Schedule.Weekdays = nil
	trManual, err := s.SaveTaskTrigger(ctx, p, root.ID, inPlaceCfg, now)
	requireP0(t, err)

	fire2, err := s.DispatchTaskTriggerWithNote(ctx, p, trManual.ID, trManual.Revision, "run-2", "step 2 note", now, nil)
	requireP0(t, err)
	if fire2.Task == root.ID || fire2.InPlace || fire2.Revision != 1 {
		t.Fatalf("unexpected fire2: %+v", fire2)
	}
	replay, err := s.DispatchTaskTriggerWithNote(ctx, p, trManual.ID, trManual.Revision, "run-2", "step 2 note", now, nil)
	requireP0(t, err)
	if !replay.Replay || replay.Task != fire2.Task || replay.InPlace || replay.Revision != 1 {
		t.Fatalf("unexpected replay: %+v", replay)
	}
	c2, err := s.ReserveResearchCall(ctx, fire2.Task, "m", ModelPricing{}, 10, 10, false)
	requireP0(t, err)
	achieveTestRun(t, s, ctx, fire2.Task, "r2 summary")

	fire3, err := s.DispatchTaskTriggerWithNote(ctx, p, trManual.ID, trManual.Revision, "run-3", "step 3 note", now, nil)
	requireP0(t, err)
	if fire3.Task == root.ID || fire3.Task == fire2.Task || fire3.InPlace || fire3.Revision != 1 {
		t.Fatalf("unexpected fire3: %+v", fire3)
	}
	c3, err := s.ReserveResearchCall(ctx, fire3.Task, "m", ModelPricing{}, 10, 10, false)
	requireP0(t, err)
	var f2ID, f3ID int64
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT fire_id FROM public.research_call_charges WHERE id=$1`, c2).Scan(&f2ID))
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT fire_id FROM public.research_call_charges WHERE id=$1`, c3).Scan(&f3ID))
	if f2ID != fire2.ID || f3ID != fire3.ID || f2ID == f3ID {
		t.Fatalf("expected isolated fire charges: f2=%d f3=%d fire2=%d fire3=%d", f2ID, f3ID, fire2.ID, fire3.ID)
	}
	after3, err := s.GetExploration(ctx, root.ID)
	requireP0(t, err)
	if after3.Description != "base desc" {
		t.Fatalf("root description should stay clean across follow-up runs, got %q", after3.Description)
	}
	achieveTestRun(t, s, ctx, fire3.Task, "r3 summary")

	cleanCfg := inPlaceCfg
	cleanCfg.Revision = trManual.Revision
	cleanCfg.WorkspaceMode = WorkspaceModeClean
	trClean, err := s.SaveTaskTrigger(ctx, p, root.ID, cleanCfg, now)
	requireP0(t, err)
	fire4, err := s.DispatchTaskTriggerWithNote(ctx, p, trClean.ID, trClean.Revision, "run-4-clean", "fresh check", now, nil)
	requireP0(t, err)
	if fire4.State != "started" || fire4.InPlace || fire4.Task == root.ID || fire4.Revision != 1 {
		t.Fatalf("expected clean child task, got %+v", fire4)
	}
	achieveTestRun(t, s, ctx, fire4.Task, "clean run 4 summary")

	execs, err := s.WorkbenchExecutions(ctx, p, fmt.Sprintf("react:%d", root.ID))
	requireP0(t, err)
	if len(execs) != 4 {
		t.Fatalf("expected 4 total executions, got %d: %+v", len(execs), execs)
	}
	if execs[0].Ordinal != 4 || *execs[0].ExplorationID != fire4.Task || execs[3].Ordinal != 1 || execs[3].Revision != 1 {
		t.Fatalf("unexpected execution ordering: %+v", execs)
	}
	diff, err := s.ExecutionDiffBySpec(ctx, p, fmt.Sprintf("react:%d", root.ID), fmt.Sprintf("%d:1", fire2.Task), fmt.Sprintf("%d:1", fire4.Task))
	requireP0(t, err)
	if !strings.Contains(diff, "r2 summary") || !strings.Contains(diff, "clean run 4 summary") {
		t.Fatalf("expected cross-mode diff, got: %s", diff)
	}
}

func TestContinuousTriggerStopsWhenGoalFulfilled(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	now := time.Now().UTC()

	root, err := s.CreateExploration(ctx, p, nil, "pentest target", "find and verify auth bypass", 2, 0)
	requireP0(t, err)
	cfg := TriggerConfig{
		Kind:            "continuous",
		CooldownSeconds: 0,
		MaxRuns:         0,
		WorkspaceMode:   WorkspaceModeInherit,
		Carryover:       true,
		Schedule:        testSchedulePlanConfig().Schedule,
		Limits:          testSchedulePlanConfig().Limits,
	}
	cfg.Schedule.At = ""
	cfg.Schedule.Weekdays = nil
	tr, err := s.SaveTaskTrigger(ctx, p, root.ID, cfg, now)
	requireP0(t, err)
	tr, err = s.SwitchTaskTrigger(ctx, p, tr.ID, tr.Revision, true, now)
	requireP0(t, err)

	err = s.SaveExplorationHandoff(ctx, root.ID, TaskHandoff{
		ProgressSummary: "auth bypass confirmed and PoC delivered",
		GoalFulfilled:   true,
	})
	requireP0(t, err)
	achieveTestRun(t, s, ctx, root.ID, "target complete")

	var enabled bool
	var next sql.NullTime
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT enabled, next_slot FROM public.workbench_triggers WHERE id=$1`, tr.ID).Scan(&enabled, &next))
	if enabled || next.Valid {
		t.Fatalf("expected trigger stopped on goal_fulfilled=true, got enabled=%v next=%v", enabled, next)
	}
}

func TestDeleteArchivedInPlaceRun(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	root, err := s.CreateExploration(ctx, p, nil, "history", "keep root", 1, 0)
	requireP0(t, err)
	achieveTestRun(t, s, ctx, root.ID, "run 1 archived")

	var entityID, confirmedFactID, dismissedFactID, liveFactID int64
	requireP0(t, s.pool.QueryRowContext(ctx, `INSERT INTO public.knowledge_entities(project_id,kind,label,canonical) VALUES($1,'system','target','target') RETURNING id`, p).Scan(&entityID))
	requireP0(t, s.pool.QueryRowContext(ctx, `INSERT INTO public.exploration_nodes(exploration_id,revision,kind,state,origin,payload) VALUES($1,1,'fact','confirmed','worker','{"summary":"confirmed fact"}') RETURNING id`, root.ID).Scan(&confirmedFactID))
	requireP0(t, s.pool.QueryRowContext(ctx, `INSERT INTO public.exploration_nodes(exploration_id,revision,kind,state,origin,payload) VALUES($1,1,'fact','dismissed','worker','{"summary":"dismissed fact"}') RETURNING id`, root.ID).Scan(&dismissedFactID))
	requireP0(t, s.pool.QueryRowContext(ctx, `INSERT INTO public.exploration_nodes(exploration_id,revision,kind,state,origin,payload) VALUES($1,2,'fact','confirmed','worker','{"summary":"live fact"}') RETURNING id`, root.ID).Scan(&liveFactID))

	var confirmedKID, dismissedKID, liveKID int64
	requireP0(t, s.pool.QueryRowContext(ctx, `INSERT INTO public.knowledge_versions(project_id,subject_id,predicate,category,body,evidence,source_task,source_node,state) VALUES($1,$2,'confirmed','fact','keep verified','receipt-1',$3,$4,'verified') RETURNING id`, p, entityID, root.ID, confirmedFactID).Scan(&confirmedKID))
	requireP0(t, s.pool.QueryRowContext(ctx, `INSERT INTO public.knowledge_versions(project_id,subject_id,predicate,category,body,evidence,source_task,source_node,state) VALUES($1,$2,'dismissed','fact','withdraw invalid','receipt-2',$3,$4,'verified') RETURNING id`, p, entityID, root.ID, dismissedFactID).Scan(&dismissedKID))
	requireP0(t, s.pool.QueryRowContext(ctx, `INSERT INTO public.knowledge_versions(project_id,subject_id,predicate,category,body,evidence,source_task,source_node,state) VALUES($1,$2,'live','fact','keep intact','receipt-3',$3,$4,'verified') RETURNING id`, p, entityID, root.ID, liveFactID).Scan(&liveKID))

	_, err = s.pool.ExecContext(ctx, `INSERT INTO public.exploration_revisions(
 exploration_id,revision,goal,description,inputs,constraints,run_archived,status,summary,started_at,finished_at)
 SELECT id,revision,goal,description,'{}'::jsonb,'[]'::jsonb,true,status,summary,created_at,updated_at
 FROM public.explorations WHERE id=$1`, root.ID)
	requireP0(t, err)
	_, err = s.pool.ExecContext(ctx, `UPDATE public.explorations SET revision=2,status='achieved',summary='run 2 live' WHERE id=$1`, root.ID)
	requireP0(t, err)
	execs, err := s.WorkbenchExecutions(ctx, p, fmt.Sprintf("react:%d", root.ID))
	requireP0(t, err)
	if len(execs) < 2 {
		t.Fatalf("expected archived history plus current run, got %+v", execs)
	}
	var archivedKey string
	for _, item := range execs {
		if item.Revision == 1 {
			archivedKey = item.Key
		}
	}
	if archivedKey == "" {
		t.Fatalf("missing archived execution: %+v", execs)
	}
	requireP0(t, s.DeleteWorkbenchExecution(ctx, p, fmt.Sprintf("react:%d", root.ID), archivedKey, DeletionHooks{
		Stop:  func(DeletionScope) error { return nil },
		Stage: func(DeletionScope) error { return nil },
	}))
	left, err := s.WorkbenchExecutions(ctx, p, fmt.Sprintf("react:%d", root.ID))
	requireP0(t, err)
	if len(left) != 1 || left[0].Revision != 2 {
		t.Fatalf("expected only current run after deleting archive, got %+v", left)
	}
	live, err := s.GetExploration(ctx, root.ID)
	requireP0(t, err)
	if live == nil || live.Revision != 2 {
		t.Fatalf("root task should remain after deleting archived run, got %+v", live)
	}

	checkKnowledge := func(id int64, wantState string, wantDetached bool) {
		t.Helper()
		var state string
		var srcTask, srcNode sql.NullInt64
		requireP0(t, s.pool.QueryRowContext(ctx, `SELECT state, source_task, source_node FROM public.knowledge_versions WHERE id=$1`, id).Scan(&state, &srcTask, &srcNode))
		if state != wantState {
			t.Fatalf("knowledge %d state=%q, want %q", id, state, wantState)
		}
		if wantDetached && (srcTask.Valid || srcNode.Valid) {
			t.Fatalf("knowledge %d expected detached source, got task=%v node=%v", id, srcTask, srcNode)
		}
		if !wantDetached && (!srcTask.Valid || !srcNode.Valid || srcTask.Int64 != root.ID || srcNode.Int64 != liveFactID) {
			t.Fatalf("knowledge %d expected intact live source (%d,%d), got task=%v node=%v", id, root.ID, liveFactID, srcTask, srcNode)
		}
	}
	checkKnowledge(confirmedKID, "verified", true)
	checkKnowledge(dismissedKID, "withdrawn", true)
	checkKnowledge(liveKID, "verified", false)
}

func TestWorkbenchExecutionsIgnoreEditRevisions(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	root, err := s.CreateExploration(ctx, p, nil, "initial desc", "initial goal", 1, 0)
	requireP0(t, err)

	newDesc := "updated desc"
	newGoal := "updated goal"
	res, err := s.ReviseExploration(ctx, root.ID, ExplorationEdit{
		Expected:    root.Revision,
		Description: &newDesc,
		Goal:        &newGoal,
	})
	requireP0(t, err)
	if !res.Replaced || res.Task.Revision != 2 {
		t.Fatalf("expected replaced revision 2, got replaced=%v rev=%d", res.Replaced, res.Task.Revision)
	}

	taskKey := fmt.Sprintf("react:%d", root.ID)
	task, err := s.WorkbenchTask(ctx, p, taskKey)
	requireP0(t, err)
	if task.ExecutionCount != 1 {
		t.Fatalf("expected execution count 1 after edit, got %d", task.ExecutionCount)
	}
	execs, err := s.WorkbenchExecutions(ctx, p, taskKey)
	requireP0(t, err)
	wantKey := fmt.Sprintf("exp:%d", root.ID)
	if len(execs) != 1 || execs[0].Key != wantKey || execs[0].Revision != 2 || execs[0].Ordinal != 1 {
		t.Fatalf("expected single live execution %q r2 ordinal 1, got %+v", wantKey, execs)
	}
	err = s.DeleteWorkbenchExecution(ctx, p, taskKey, fmt.Sprintf("exp:%d:r1", root.ID), DeletionHooks{
		Stop:  func(DeletionScope) error { return nil },
		Stage: func(DeletionScope) error { return nil },
	})
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected ErrNoRows deleting non-archived edit revision, got %v", err)
	}
	if err = s.deleteArchivedRunRevision(ctx, p, root.ID, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected ErrNoRows from deleteArchivedRunRevision on edit revision, got %v", err)
	}
}
