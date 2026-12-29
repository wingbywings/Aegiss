package runstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestWorkbenchAutomationAndQuarantine(t *testing.T) {
	ctx, s, dsn, p := gitFixture(t)
	root, err := s.CreateExplorationWithPolicy(ctx, p, nil, "Plan", "Repeat me", 1, 0, false, nil, "en", true, true, Acceptance{Confirm: true})
	requireP0(t, err)
	requireP0(t, s.SetExplorationStatus(ctx, root.ID, "cancelled", "old"))
	now := time.Now().UTC()
	cfg := TriggerConfig{Kind: "manual", Limits: m3Config().Limits, Acceptance: &Acceptance{Confirm: true}}
	g, err := s.SaveTaskTrigger(ctx, p, root.ID, cfg, now)
	requireP0(t, err)
	fire, err := s.DispatchTaskTrigger(ctx, p, g.ID, g.Revision, "review-1", now, &TaskFileBatch{})
	requireP0(t, err)
	if fire.Task == 0 || fire.State != "started" {
		t.Fatal(fire)
	}
	repeat, err := s.DispatchTaskTrigger(ctx, p, g.ID, g.Revision, "review-1", now, &TaskFileBatch{})
	requireP0(t, err)
	if !repeat.Replay || repeat.ID != fire.ID {
		t.Fatal("replay", repeat)
	}
	_, metered, err := s.PrepareResearchRun(ctx, fire.Task)
	requireP0(t, err)
	if !metered {
		t.Fatal("unmetered")
	}
	if err = s.ResizeExploration(ctx, fire.Task, cfg.Limits.Workers+1); !errors.Is(err, ErrPeriodWorkerLimit) {
		t.Fatal("worker cap", err)
	}
	tasks, err := s.WorkbenchTasks(ctx, p)
	requireP0(t, err)
	key := fmt.Sprintf("react:%d", root.ID)
	if len(tasks) != 1 || tasks[0].Key != key || tasks[0].ExecutionCount != 2 {
		t.Fatal(tasks)
	}
	latest := tasks[0].LatestExecution
	if latest == nil || latest.ExplorationID == nil || *latest.ExplorationID != fire.Task || latest.TurboMode || !latest.RestrictedWrites || latest.AcceptanceConfig == nil || !latest.AcceptanceConfig.Confirm {
		t.Fatalf("execution %#v", latest)
	}
	diff, err := s.ExecutionDiff(ctx, p, key, root.ID, fire.Task)
	requireP0(t, err)
	if !strings.Contains(diff, "-Status cancelled") || !strings.Contains(diff, "+Status open") {
		t.Fatal(diff)
	}
	raw, err := s.TaskAutomation(ctx, p, root.ID)
	requireP0(t, err)
	var info struct {
		Triggers []TaskTrigger
		Fires    []ResearchFire
	}
	if err = json.Unmarshal(raw, &info); err != nil || len(info.Triggers) != 1 || len(info.Fires) != 1 {
		t.Fatal(err, string(raw))
	}
	plan := m3Config()
	schedule, err := s.SaveTaskTrigger(ctx, p, root.ID, TriggerConfig{Kind: "schedule", Schedule: plan.Schedule, Limits: plan.Limits}, now)
	requireP0(t, err)
	_, err = s.SwitchTaskTrigger(ctx, p, schedule.ID, schedule.Revision, true, now)
	requireP0(t, err)
	restored := restoreGitFixture(t, ctx, dsn, p)
	raw, err = restored.TaskAutomation(ctx, p, root.ID)
	requireP0(t, err)
	if err = json.Unmarshal(raw, &info); err != nil || len(info.Triggers) != 2 || info.Triggers[0].Enabled || info.Triggers[1].Enabled || info.Triggers[1].Next != nil {
		t.Fatal("not isolated", err, string(raw))
	}
	after, err := restored.GetExploration(ctx, fire.Task)
	requireP0(t, err)
	if after.Status != "paused" {
		t.Fatal(after.Status)
	}
}
