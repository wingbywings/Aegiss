package runstore

import (
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestTaskTriggerManual(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	now := time.Now().UTC()
	root, err := s.CreateExplorationWithPolicy(ctx, p, nil, "root description", "repeatable objective", 2, 0, false, nil, "", true, true, Acceptance{File: "metrics.json"})
	requireP0(t, err)
	cfg := TriggerConfig{Kind: "manual", Limits: m3Config().Limits, Carryover: true, Acceptance: &Acceptance{Confirm: true}}
	cfg.Limits.Workers = 1
	trigger, err := s.SaveTaskTrigger(ctx, p, root.ID, cfg, now)
	requireP0(t, err)
	if !trigger.Enabled || trigger.Next != nil || trigger.Revision != 1 {
		t.Fatal(trigger)
	}
	if _, err = s.SaveTaskTrigger(ctx, p, root.ID, cfg, now); !errors.Is(err, ErrResearchConflict) {
		t.Fatal("stale create", err)
	}
	if _, err = s.SaveTaskTrigger(ctx, p+1, root.ID, cfg, now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("foreign", err)
	}
	if _, err = s.DispatchTaskTrigger(ctx, p, trigger.ID, 1, "", now, nil); !errors.Is(err, ErrResearch) {
		t.Fatal("automatic manual", err)
	}
	skipped, err := s.DispatchTaskTrigger(ctx, p, trigger.ID, 1, "busy", now, nil)
	requireP0(t, err)
	if skipped.State != "skipped" || skipped.Task != 0 || skipped.Reason != "prior_active" {
		t.Fatal(skipped)
	}
	_, err = s.pool.ExecContext(ctx, "UPDATE public.explorations SET status='achieved',summary='historical fixture' WHERE id=$1", root.ID)
	requireP0(t, err)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := s.DispatchTaskTrigger(ctx, p, trigger.ID, 1, "same", now, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	run, err := s.DispatchTaskTrigger(ctx, p, trigger.ID, 1, "same", now, nil)
	requireP0(t, err)
	if !run.Replay || run.State != "started" || run.Task == 0 {
		t.Fatal(run)
	}
	if _, err = s.SaveTaskTrigger(ctx, p, run.Task, cfg, now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("recursive", err)
	}
	var count int
	var frozen bool
	err = s.pool.QueryRowContext(ctx, `SELECT count(*),bool_and(e.restricted_writes AND NOT e.turbo_mode AND e.goal='repeatable objective' AND e.max_workers=1
 AND e.deadline_unix=$3 AND f.source_execution_id=$2 AND f.frozen_input->>'source_summary'='historical fixture'
 AND f.frozen_input->'acceptance' @> '{"file":"metrics.json","confirm":true}'::jsonb)
 FROM public.research_fires f JOIN public.explorations e ON e.id=f.exploration_id WHERE f.trigger_id=$1`, trigger.ID, root.ID, now.Add(time.Hour).Unix()).Scan(&count, &frozen)
	requireP0(t, err)
	if count != 1 || !frozen {
		t.Fatal(count, frozen)
	}
	cfg.Revision = trigger.Revision
	updated, err := s.SaveTaskTrigger(ctx, p, root.ID, cfg, now)
	requireP0(t, err)
	if updated.Revision != 2 {
		t.Fatal(updated)
	}
	if _, err = s.SwitchTaskTrigger(ctx, p, trigger.ID, 1, false, now); !errors.Is(err, ErrResearchConflict) {
		t.Fatal("stale switch", err)
	}
	if _, err = s.DispatchTaskTrigger(ctx, p, trigger.ID, 1, "stale", now, nil); !errors.Is(err, ErrResearchConflict) {
		t.Fatal("stale run", err)
	}
	_, err = s.SwitchTaskTrigger(ctx, p, trigger.ID, 2, false, now)
	requireP0(t, err)
	if _, err = s.DispatchTaskTrigger(ctx, p, trigger.ID, 3, "off", now, nil); !errors.Is(err, ErrResearchConflict) {
		t.Fatal("disabled", err)
	}
	replay, err := s.DispatchTaskTrigger(ctx, p, trigger.ID, 1, "same", now, nil)
	requireP0(t, err)
	if replay.ID != run.ID || replay.Task != run.Task || !replay.Replay {
		t.Fatal(replay)
	}
}

func TestTaskTriggerSchedule(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	now := time.Date(2027, 5, 1, 12, 0, 0, 0, time.UTC)
	root, err := s.CreateExploration(ctx, p, nil, "", "scheduled", 1, 0)
	requireP0(t, err)
	c := m3Config()
	c.Schedule.Weekdays = nil
	c.Schedule.At = ""
	cfg := TriggerConfig{Kind: "schedule", Interval: &ResearchInterval{Unit: "hours", Every: 1}, Schedule: c.Schedule, Limits: c.Limits}
	trigger, err := s.SaveTaskTrigger(ctx, p, root.ID, cfg, now)
	requireP0(t, err)
	if trigger.Enabled || trigger.Next != nil {
		t.Fatal(trigger)
	}
	trigger, err = s.SwitchTaskTrigger(ctx, p, trigger.ID, trigger.Revision, true, now)
	requireP0(t, err)
	if trigger.Next == nil || !trigger.Next.Equal(now.Add(time.Hour)) {
		t.Fatal(trigger)
	}
	slot := now.Add(3 * time.Hour)
	f, err := s.DispatchTaskTrigger(ctx, p, trigger.ID, 0, "", slot, nil)
	requireP0(t, err)
	if f.State != "waiting" || f.Task != 0 {
		t.Fatal(f)
	}
	requireP0(t, s.SetExplorationStatus(ctx, root.ID, "cancelled", "stopped"))
	started, err := s.DispatchTaskTrigger(ctx, p, trigger.ID, 0, "", slot, nil)
	requireP0(t, err)
	if started.ID != f.ID || started.State != "started" || started.Task == 0 {
		t.Fatal(started)
	}
	empty, err := s.DispatchTaskTrigger(ctx, p, trigger.ID, 0, "", slot, nil)
	requireP0(t, err)
	if empty.ID != 0 {
		t.Fatal(empty)
	}
	var total, merged int
	err = s.pool.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE state='merged') FROM public.research_fires WHERE trigger_id=$1`, trigger.ID).Scan(&total, &merged)
	requireP0(t, err)
	if total != 3 || merged != 2 {
		t.Fatal(total, merged)
	}
}

func TestTaskTriggerDependencyWithdrawalAndIsolation(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	now := time.Now().UTC()
	a, err := s.PublishDomainArtifact(ctx, p, DomainArtifact{Name: "input", Path: "input.md", Kind: ArtifactMaterial}, []byte("sample"))
	requireP0(t, err)
	root, err := s.CreateExplorationWithFiles(ctx, p, nil, "", "check", 1, 0, false, &TaskFileBatch{Dependencies: []DependencyChoice{{ArtifactID: a.ID, Inherit: true}}})
	requireP0(t, err)
	requireP0(t, s.SetExplorationStatus(ctx, root.ID, "cancelled", "stopped"))
	cfg := TriggerConfig{Kind: "manual", Limits: m3Config().Limits}
	tr, err := s.SaveTaskTrigger(ctx, p, root.ID, cfg, now)
	requireP0(t, err)
	requireP0(t, s.WithdrawDomainArtifact(ctx, p, a.ID))
	f, err := s.DispatchTaskTrigger(ctx, p, tr.ID, tr.Revision, "withdrawal", now, nil)
	requireP0(t, err)
	if f.State != "skipped" || f.Task != 0 || f.Reason != "dependency_unavailable" {
		t.Fatal(f)
	}
	_, _, research, err := s.CreateResearch(ctx, ResearchStart{ProjectID: p, Title: "research", Scope: m2Scope(1)})
	requireP0(t, err)
	if _, err = s.SaveTaskTrigger(ctx, p, research.ID, cfg, now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("research task accepted", err)
	}
}
