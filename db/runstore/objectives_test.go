package runstore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/objective"
)

func TestObjectiveMissedWindowAndRepeatedDispatch(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, "Scheduled work", "project")
	if err != nil {
		t.Fatal(err)
	}
	for _, policy := range []string{"latest", "skip", "all"} {
		t.Run(policy, func(t *testing.T) {
			task, err := store.SaveProjectTask(ctx, project.ID, 0, 0, json.RawMessage(`{"goal":"Write scheduled report","outputs":["report.txt"]}`), "task-"+policy)
			if err != nil {
				t.Fatal(err)
			}
			item, err := store.CreateObjective(ctx, project.ID, Objective{
				Task: task.ID, TaskRevision: task.Revision, Name: policy, Kind: "schedule",
				Schedule: &objective.Schedule{Timezone: "Asia/Shanghai", At: "08:30", WindowMinutes: 30, Misfire: policy},
			}, "objective-"+policy)
			if err != nil {
				t.Fatal(err)
			}
			// Shanghai 08:30 is 00:30 UTC. Two earlier slots were missed.
			start := time.Date(2026, time.October, 1, 0, 30, 0, 0, time.UTC)
			if _, err := pool.ExecContext(ctx, `UPDATE public.objectives SET next_due=$3,check_after=$3 WHERE project_id=$1 AND id=$2`,
				project.ID, item.ID, start); err != nil {
				t.Fatal(err)
			}
			after := start.Add(48*time.Hour + 50*time.Minute)
			if err := store.AdvanceObjective(ctx, after, project.ID); err != nil {
				t.Fatal(err)
			}
			fires, err := store.ObjectiveFires(ctx, project.ID, item.ID)
			if err != nil {
				t.Fatal(err)
			}
			parts := map[string]int{}
			for _, fire := range fires {
				parts[fire.State]++
			}
			wantPending := map[string]int{"latest": 1, "skip": 0, "all": 3}[policy]
			if len(fires) != 3 || parts["pending"] != wantPending || parts["skipped"] != 3-wantPending {
				t.Fatalf("bad catch-up accounting: %+v", fires)
			}
			inside := time.Date(2026, time.October, 4, 0, 35, 0, 0, time.UTC)
			var workers sync.WaitGroup
			for range 6 {
				workers.Go(func() {
					if err := store.AdvanceObjective(ctx, inside, project.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
						t.Error(err)
					}
				})
			}
			workers.Wait()
			runs, err := store.ListProjectRuns(ctx, project.ID, task.ID, 0, 10)
			if err != nil || len(runs) != 1 {
				t.Fatalf("expected one Run: %v %v", runs, err)
			}
			fires, err = store.ObjectiveFires(ctx, project.ID, item.ID)
			if err != nil {
				t.Fatal(err)
			}
			queued := 0
			for _, fire := range fires {
				if fire.State == "queued" {
					queued++
				}
				if fire.Run != 0 && fire.Run != runs[0].ID {
					t.Fatalf("unexpected Run: %+v", fire)
				}
			}
			if queued != 1 || len(fires) != 4 {
				t.Fatalf("bad post-window accounting: %+v", fires)
			}
			if _, err := store.ControlObjective(ctx, project.ID, item.ID, item.Revision, "closed"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestObjectiveUpstreamDoesNotConsumeItsLineage(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, "Upstream", "project")
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.SaveProjectTask(ctx, project.ID, 0, 0, json.RawMessage(`{"goal":"upstream fixture"}`), "task")
	if err != nil {
		t.Fatal(err)
	}
	item, err := store.CreateObjective(ctx, project.ID, Objective{Task: task.ID, TaskRevision: task.Revision,
		Name: "listen", Kind: "event", EventKind: "upstream", EventSource: "fixture"}, "listen")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := writeProjectEvent(ctx, tx, project.ID, ProjectEvent{Kind: "upstream", Source: "fixture", Key: "upstream-1", Version: "v1"}, []int64{item.ID}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := store.AdvanceObjective(ctx, time.Now().Add(time.Second), project.ID); err != nil {
		t.Fatal(err)
	}
	fires, err := store.ObjectiveFires(ctx, project.ID, item.ID)
	if err != nil || len(fires) != 1 || fires[0].State != "skipped" || fires[0].Run != 0 {
		t.Fatalf("cycle was not skipped: %v %v", fires, err)
	}
}

func TestObjectiveDeduplicatesFileEvents(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, "Snapshots", "project")
	if err != nil {
		t.Fatal(err)
	}
	for _, digest := range []string{"a", "a", "b"} {
		if _, err := store.SubmitProjectEvent(ctx, project.ID, ProjectEvent{Kind: "file", Source: "feedback.txt", Key: "sha256:" + digest, Version: digest}); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	err = pool.QueryRowContext(ctx, `SELECT count(*) FROM public.project_events WHERE project_id=$1
		AND kind='file' AND source='feedback.txt'`, project.ID).Scan(&count)
	if err != nil || count != 2 {
		t.Fatalf("same event digest should fire once: count=%d err=%v", count, err)
	}
}
