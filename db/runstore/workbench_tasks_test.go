package runstore

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestWorkbenchTaskProjection(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	other, err := s.CreateProject(ctx, "other", "other")
	requireP0(t, err)
	check := Acceptance{File: "result.txt", Confirm: true}
	ordinary, err := s.CreateExplorationWithPolicy(ctx, project, nil, "Single", "goal", 1, 0, true, nil, "", true, true, check)
	requireP0(t, err)
	series, period, exp, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "Series", Scope: m2Scope(1)})
	requireP0(t, err)
	if ordinary.ID != series.ID {
		t.Fatalf("expected overlapping identities %d and %d", ordinary.ID, series.ID)
	}
	plan, err := s.SaveResearchPlan(ctx, ResearchPlan{Project: project, Series: series.ID, Config: m3Config()}, time.Now().UTC())
	requireP0(t, err)
	var detached int64
	err = s.pool.QueryRowContext(ctx, `INSERT INTO public.research_periods(project_id,series_id,period_no,frozen_input,frozen_digest,status)
	SELECT project_id,series_id,2,frozen_input,frozen_digest,'archived' FROM public.research_periods WHERE project_id=$1 AND id=$2 RETURNING id`, project, period.ID).Scan(&detached)
	requireP0(t, err)

	// Ensure each entry point also works on a read-only connection.
	s.pool.SetMaxOpenConns(1)
	_, err = s.pool.ExecContext(ctx, "SET default_transaction_read_only=on")
	requireP0(t, err)
	t.Cleanup(func() { _, _ = s.pool.ExecContext(ctx, "RESET default_transaction_read_only") })
	reactKey := fmt.Sprintf("react:%d", ordinary.ID)
	seriesKey := fmt.Sprintf("research:%d", series.ID)
	tasks, err := s.WorkbenchTasks(ctx, project)
	requireP0(t, err)
	if len(tasks) != 2 || tasks[0].ProjectID != project || tasks[1].ProjectID != project || tasks[0].Key == tasks[1].Key {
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
	item, err = s.WorkbenchTask(ctx, project, seriesKey)
	requireP0(t, err)
	if item.Kind != "research" || item.Title != series.Title || item.ExecutionCount != 2 || len(item.Triggers) != 2 || item.Triggers[1].Key != fmt.Sprintf("plan:%d", plan.ID) || item.Triggers[1].Enabled || item.Triggers[1].Revision != plan.Revision {
		t.Fatal(item)
	}
	history, err := s.WorkbenchExecutions(ctx, project, seriesKey)
	requireP0(t, err)
	if len(history) != 2 || history[0].Ordinal != 2 || history[0].ExplorationID != nil || history[0].PeriodID == nil || *history[0].PeriodID != detached || history[0].Status != "archived" || item.LatestExecution == nil || history[0].Key != item.LatestExecution.Key {
		t.Fatal(history)
	}
	if history[1].ExplorationID == nil || *history[1].ExplorationID != exp.ID || history[1].Key != fmt.Sprintf("period:%d", period.ID) || history[1].TaskKey != seriesKey {
		t.Fatal(history[1])
	}
	for _, v := range []struct {
		project int64
		key     string
	}{
		{other.ID, reactKey}, {other.ID, seriesKey}, {project, fmt.Sprintf("react:%d", exp.ID)}, {project, ""}, {project, "invalid"}, {project, "research:01"},
	} {
		if _, err = s.WorkbenchTask(ctx, v.project, v.key); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(v, err)
		}
		if _, err = s.WorkbenchExecutions(ctx, v.project, v.key); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(v, err)
		}
	}
}

func TestWorkbenchPeriodAcceptance(t *testing.T) {
	ctx, s, plan, version, _ := m3Plan(t, m3Config())
	key := fmt.Sprintf("research:%d", plan.Series)
	item, err := s.WorkbenchTask(ctx, plan.Project, key)
	requireP0(t, err)
	if item.LatestExecution == nil || item.LatestExecution.Acceptance != "confirmed" || len(item.Triggers) != 2 || !item.Triggers[1].Enabled || item.Triggers[1].NextAt == nil || !item.Triggers[1].NextAt.Equal(plan.Next) {
		t.Fatal(item)
	}
	_, err = s.DispatchResearch(ctx, plan.Project, plan.ID, 0, "", plan.Next)
	requireP0(t, err)
	runs, err := s.WorkbenchExecutions(ctx, plan.Project, key)
	requireP0(t, err)
	if len(runs) != 2 || runs[0].SourceVersionID == nil || *runs[0].SourceVersionID != version || runs[0].Acceptance != "" || runs[1].Acceptance != "confirmed" {
		t.Fatal(runs)
	}
}
