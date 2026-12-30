package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func achieveTestRun(t *testing.T, s *AegissStore, ctx context.Context, expID int64, summary string) {
	t.Helper()
	g := s.ExplorationGraph(expID)
	goalID, err := g.AddNode(ctx, NodeKindGoal, map[string]any{"summary": "complete run"}, 1, "open", "system")
	requireP0(t, err)
	intentID, err := g.AddNode(ctx, NodeKindIntent, map[string]any{"summary": "execute"}, 1, "running", "planner")
	requireP0(t, err)
	requireP0(t, g.Link(ctx, goalID, intentID, RelSpawns))
	var attemptID int64
	requireP0(t, s.pool.QueryRowContext(ctx, `INSERT INTO public.exploration_attempts(exploration_id,revision,intent_id,owner,state) VALUES($1,1,$2,'w1','done') RETURNING id`, expID, intentID).Scan(&attemptID))
	_, err = s.pool.ExecContext(ctx, `UPDATE public.exploration_nodes SET state='done',owner='w1',attempt_id=$2 WHERE id=$1`, intentID, attemptID)
	requireP0(t, err)
	factID, err := g.AddNode(ctx, NodeKindFact, map[string]any{"summary": "verified", "evidence": "live check", "confidence": "observed"}, 0, "confirmed", "w1")
	requireP0(t, err)
	_, err = s.pool.ExecContext(ctx, `UPDATE public.exploration_nodes SET attempt_id=$2 WHERE id=$1`, factID, attemptID)
	requireP0(t, err)
	requireP0(t, g.Link(ctx, intentID, factID, RelYields))
	requireP0(t, g.ProveGoal(ctx, goalID, []int64{factID}, "ok"))
	requireP0(t, s.SetExplorationStatus(ctx, expID, "achieved", summary))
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

	achieveTestRun(t, s, ctx, root.ID, "run 1 done")

	due, err := s.DueTaskTriggers(ctx, time.Now().Add(time.Second))
	requireP0(t, err)
	if len(due) != 1 || due[0][1] != tr.ID {
		t.Fatalf("expected continuous trigger due, got %v", due)
	}

	var copiedFrom, copiedTo int64
	batch := &TaskFileBatch{
		InheritWorkspace: func(src, dst int64) ([]string, error) {
			copiedFrom, copiedTo = src, dst
			return []string{"state.json", "scripts/check.py"}, nil
		},
	}
	fire, err := s.DispatchTaskTrigger(ctx, p, tr.ID, 0, "", time.Now().Add(time.Second), batch)
	requireP0(t, err)
	if fire.State != "started" || fire.Task == 0 {
		t.Fatalf("expected follow-up started, got %+v", fire)
	}
	if copiedFrom != root.ID || copiedTo != fire.Task {
		t.Fatalf("expected workspace inherit %d->%d, got %d->%d", root.ID, fire.Task, copiedFrom, copiedTo)
	}
	run2, err := s.GetExploration(ctx, fire.Task)
	requireP0(t, err)
	if !strings.Contains(run2.Description, "found candidate pair A") || !strings.Contains(run2.Description, "state.json") {
		t.Fatalf("expected handoff & inherited files in description: %s", run2.Description)
	}
	var rootReq, run2Req string
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT requirements::text FROM public.exploration_requirements WHERE exploration_id=$1 AND revision=1 AND goal_id=0`, root.ID).Scan(&rootReq))
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT requirements::text FROM public.exploration_requirements WHERE exploration_id=$1 AND revision=1 AND goal_id=0`, run2.ID).Scan(&run2Req))
	if run2Req != rootReq {
		t.Fatalf("expected appended continuous context not to alter frozen root requirements: root=%s run2=%s", rootReq, run2Req)
	}

	// Same-lineage report authorization allows run2 to reference root.ID.
	if _, err := s.RelatedReport(ctx, p, run2.ID, 0, root.ID); errors.Is(err, ErrReportUnauthorized) {
		t.Fatalf("expected same-lineage authorization, got ErrReportUnauthorized")
	}

	// Achieve run 2; max_runs=2 must auto-disable continuous trigger.
	achieveTestRun(t, s, ctx, run2.ID, "run 2 done")

	var stillEnabled bool
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT enabled FROM public.workbench_triggers WHERE id=$1`, tr.ID).Scan(&stillEnabled))
	if stillEnabled {
		t.Fatal("expected continuous trigger to stop after max_runs=2")
	}

	diff, err := s.ExecutionDiff(ctx, p, fmt.Sprintf("react:%d", root.ID), root.ID, run2.ID)
	requireP0(t, err)
	if !strings.Contains(diff, "run 1 done") || !strings.Contains(diff, "run 2 done") {
		t.Fatalf("expected diff to compare runs, got: %s", diff)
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
