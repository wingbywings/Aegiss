package runstore

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/objective"
)

func TestDeleteWaitingTaskAfterCancellation(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	store, err := OpenAegiss(ctx, dsn)
	must(err)
	defer store.Close()
	must(store.SetInitialPassword(ctx, []byte("test")))
	project, err := store.CreateProject(ctx, "Task control", "project")
	must(err)
	task, err := store.SaveProjectTask(ctx, project.ID, 0, 0, json.RawMessage(`{"goal":"Write a report"}`), "task")
	must(err)
	run, err := store.CreateProjectRun(ctx, project.ID, task.ID, task.Revision, "run")
	must(err)
	claim, err := store.ClaimRunPlanning(ctx)
	must(err)
	must(store.ParkPlanning(ctx, claim, RunWait{Kind: "stalled", Reason: "private question", NeedsInput: true}))
	rows, err := store.TaskIndex(ctx, project.ID, 0, 10)
	must(err)
	var row struct {
		Version     int
		RunRevision int64 `json:"run_revision"`
		NeedsInput  bool  `json:"needs_input"`
	}
	must(json.Unmarshal(rows[0], &row))
	if !row.NeedsInput || bytes.Contains(rows[0], []byte("private question")) {
		t.Fatal(string(rows[0]))
	}
	for _, action := range []string{"delete", "archive"} {
		err := store.EditTask(ctx, project.ID, task.ID, row.Version, TaskEdit{Action: action})
		var blocker *TaskRunConflict
		if !errors.Is(err, ErrAegissConflict) || !errors.As(err, &blocker) ||
			blocker.Run != run.ID || blocker.State != "waiting" || !blocker.NeedsInput {
			t.Fatalf("%s conflict: %v", action, err)
		}
	}
	_, err = store.ControlQueuedRun(ctx, project.ID, run.ID, RunControl{
		Actor: OwnerControlActor, Revision: row.RunRevision, Action: "cancel", Key: "cancel",
	})
	must(err)
	must(store.EditTask(ctx, project.ID, task.ID, row.Version, TaskEdit{Action: "delete"}))
	rows, err = store.TaskIndex(ctx, project.ID, 0, 10)
	must(err)
	if len(rows) != 0 {
		t.Fatal("deleted task still visible")
	}
}

func TestTaskWorkspaceLifecycle(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := OpenAegiss(ctx, dsn)
	must(err)
	defer s.Close()
	must(s.SetInitialPassword(ctx, []byte("test-hash")))
	p, err := s.CreateProject(ctx, "Workspace", "project-a")
	must(err)
	other, err := s.CreateProject(ctx, "Other", "project-b")
	must(err)
	for _, kind := range []string{"calls", "events", "tools"} {
		if _, err = s.DeskRecords(ctx, 0, kind); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
	settings, err := s.Preferences(ctx, nil)
	must(err)
	var prefs TaskPreferences
	must(json.Unmarshal(settings, &prefs))
	prefs.Max = 1
	prefs.Categories = []string{"work"}
	_, err = s.Preferences(ctx, &prefs)
	must(err)
	if _, err = s.Preferences(ctx, &prefs); !errors.Is(err, ErrAegissStale) {
		t.Fatal("stale preferences", err)
	}
	ref, err := s.SaveThread(ctx, p.ID, 0, "hello", "main", "", json.RawMessage(`[{"text":"question"}]`))
	must(err)
	id, err := strconv.ParseInt(ref, 10, 64)
	must(err)
	_, err = s.SaveThread(ctx, p.ID, id, "", "main", "", json.RawMessage(`[{"text":"answer"}]`))
	must(err)
	if _, err = s.Thread(ctx, other.ID, id, true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("cross-project chat", err)
	}
	raw, err := s.Thread(ctx, p.ID, id, false)
	must(err)
	var messages []any
	must(json.Unmarshal(raw, &messages))
	if len(messages) != 2 {
		t.Fatal(string(raw))
	}
	_, err = s.Thread(ctx, p.ID, id, true)
	must(err)
	def := json.RawMessage(`{"goal":"write","description":"test","options":{"name":"Report","chain":["primary"]}}`)
	slot := objective.Schedule{Timezone: "UTC", Date: time.Now().UTC().AddDate(0, 0, 2).Format(time.DateOnly), At: "23:30", WindowMinutes: 90, Misfire: "skip", PauseAtEnd: true}
	create := func(key string, now bool) Objective {
		t.Helper()
		item, err := s.CreateScheduledTask(ctx, p.ID, def, "plan", slot, now, key)
		must(err)
		return item
	}
	item := create("later", false)
	if create("later", false).ID != item.ID {
		t.Fatal("duplicate schedule")
	}
	rows, err := s.TaskIndex(ctx, 0, 0, 10)
	must(err)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	var row struct {
		State, Name string
		Version     int
	}
	must(json.Unmarshal(rows[0], &row))
	if row.State != "draft" || row.Name != "Report" {
		t.Fatal(string(rows[0]))
	}
	chain, err := s.ModelChain(ctx, p.ID, item.Task)
	must(err)
	if len(chain) != 1 || chain[0] != "primary" {
		t.Fatal(chain)
	}
	item.Schedule.At = "22:30"
	item, err = s.Reschedule(ctx, item)
	must(err)
	if item.NextDue == nil || item.NextDue.UTC().Hour() != 22 {
		t.Fatal(item)
	}
	must(s.AdvanceObjective(ctx, *item.NextDue, p.ID))
	item, err = s.GetObjective(ctx, p.ID, item.ID)
	must(err)
	if item.NextDue != nil {
		t.Fatal("single date repeated")
	}
	var end time.Time
	must(pool.QueryRowContext(ctx, "SELECT window_end FROM public.runs WHERE task_id=$1", item.Task).Scan(&end))
	if end.UTC().Hour() != 0 || end.Minute() != 0 {
		t.Fatal(end)
	}
	if err = s.EditTask(ctx, p.ID, item.Task, row.Version, TaskEdit{Action: "archive"}); !errors.Is(err, ErrAegissConflict) {
		t.Fatal("archived a queued run", err)
	}
	now := create("now", true)
	if create("now", true).ID != now.ID {
		t.Fatal("duplicate immediate start")
	}
	var main int64
	must(pool.QueryRowContext(ctx, "SELECT id FROM public.agent_sessions WHERE path='main' ORDER BY id LIMIT 1").Scan(&main))
	var runID int64
	must(pool.QueryRowContext(ctx, "SELECT run_id FROM public.agent_sessions WHERE id=$1", main).Scan(&runID))
	segment, err := s.NewMain(ctx, p.ID, runID, main)
	must(err)
	if segment.ID == main {
		t.Fatal("segment reused")
	}
	if _, err = s.NewMain(ctx, p.ID, runID, main); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("stale main", err)
	}
	_, err = s.ClaimRunPlanning(ctx)
	must(err)
	if _, err = s.ClaimRunPlanning(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("global limit", err)
	}
	_, err = pool.ExecContext(ctx, `UPDATE public.runs SET window_end=now()-interval '1 minute' WHERE state='planning'`)
	must(err)
	must(s.PauseExpired(ctx, p.ID))
	var paused int
	must(pool.QueryRowContext(ctx, "SELECT count(*) FROM public.runs WHERE state='paused'").Scan(&paused))
	if paused != 1 {
		t.Fatal(paused)
	}
	draft := create("draft", false)
	rows, err = s.TaskIndex(ctx, p.ID, draft.Task-1, 1)
	must(err)
	must(json.Unmarshal(rows[0], &row))
	for i, action := range []string{"edit", "execution", "archive", "restore", "delete"} {
		must(s.EditTask(ctx, p.ID, draft.Task, row.Version+i, TaskEdit{Action: action, Workers: 1, Name: "edited"}))
		if err = s.EditTask(ctx, p.ID, draft.Task, row.Version, TaskEdit{Action: "edit"}); !errors.Is(err, ErrAegissStale) && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("stale edit", err)
		}
	}
	rows, err = s.TaskIndex(ctx, 0, 0, 10)
	must(err)
	if len(rows) != 2 {
		t.Fatal("deleted task visible", len(rows))
	}
}
