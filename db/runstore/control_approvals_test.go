package runstore

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
)

func TestRunControlAtomicityAndDenial(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetInitialPassword(ctx, []byte("test")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, "Approval test", "project")
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.SaveProjectTask(ctx, project.ID, 0, 0, json.RawMessage(`{"goal":"Review local file"}`), "task")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateControlPolicy(ctx, project.ID, ControlPolicy{Revision: 1, Pause: "allow", Resume: "allow", Cancel: "ask"}); !errors.Is(err, ErrAegissConflict) {
		t.Fatalf("accepted obsolete policy: %v", err)
	}
	if _, err := store.UpdateControlPolicy(ctx, project.ID, ControlPolicy{Revision: 1, Pause: "allow", Resume: "deny", Cancel: "allow"}); err != nil {
		t.Fatal(err)
	}
	t.Run("failure after run update rolls back control and outbox", func(t *testing.T) {
		run, err := store.CreateProjectRun(ctx, project.ID, task.ID, task.Revision, "atomic")
		if err != nil {
			t.Fatal(err)
		}
		request := RunControl{Actor: OwnerControlActor, Revision: run.Revision, Key: "atomic", Action: "cancel"}
		if _, err := pool.ExecContext(ctx, `CREATE FUNCTION public.test_fail_control() RETURNS trigger LANGUAGE plpgsql AS $$
   BEGIN IF NEW.state='applied' THEN RAISE EXCEPTION 'injected atomicity failure'; END IF; RETURN NEW; END $$;
   CREATE TRIGGER test_fail_control BEFORE INSERT ON public.run_control_operations
   FOR EACH ROW EXECUTE FUNCTION public.test_fail_control()`); err != nil {
			t.Fatal(err)
		}
		_, applyErr := store.ControlQueuedRun(ctx, project.ID, run.ID, request)
		if _, err := pool.ExecContext(ctx, `DROP TRIGGER test_fail_control ON public.run_control_operations; DROP FUNCTION public.test_fail_control()`); err != nil {
			t.Fatal(err)
		}
		if applyErr == nil {
			t.Fatal("fault did not abort transaction")
		}
		current, err := store.GetProjectRun(ctx, project.ID, run.ID)
		if err != nil || current.State != run.State || current.Revision != run.Revision {
			t.Fatalf("transition escaped transaction: %+v %v", current, err)
		}
		events, err := store.RunEvents(ctx, project.ID, run.ID, 0, 20)
		if err != nil || len(events) != 1 {
			t.Fatalf("events after rollback: %+v %v", events, err)
		}
		var concurrent sync.WaitGroup
		for range 12 {
			concurrent.Go(func() {
				result, err := store.ControlQueuedRun(ctx, project.ID, run.ID, request)
				if err != nil || result.State != "cancelled" || result.Revision != run.Revision+1 {
					t.Errorf("control replay: %+v %v", result, err)
				}
			})
		}
		concurrent.Wait()
		events, err = store.RunEvents(ctx, project.ID, run.ID, 0, 20)
		if err != nil || len(events) != 2 || events[1].Kind != "run.state_changed" {
			t.Fatalf("replay generated multiple effects: %+v %v", events, err)
		}
		var applied, outbox int
		if err := pool.QueryRowContext(ctx, `SELECT count(*) FROM public.run_control_operations WHERE run_id=$1 AND state='applied' AND applied_at IS NOT NULL`, run.ID).Scan(&applied); err != nil || applied != 1 {
			t.Fatalf("applied control: %d %v", applied, err)
		}
		if err := pool.QueryRowContext(ctx, `SELECT count(*) FROM public.outbox o JOIN public.run_events e ON o.event_id=e.id WHERE e.run_id=$1 AND e.kind='run.state_changed'`, run.ID).Scan(&outbox); err != nil || outbox != 1 {
			t.Fatalf("outbox effect: %d %v", outbox, err)
		}
	})
	run, err := store.CreateProjectRun(ctx, project.ID, task.ID, task.Revision, "denied")
	if err != nil {
		t.Fatal(err)
	}
	paused, err := store.ControlQueuedRun(ctx, project.ID, run.ID, RunControl{Actor: OwnerControlActor, Revision: run.Revision, Key: "pause", Action: "pause"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.ControlQueuedRun(ctx, project.ID, run.ID, RunControl{Actor: OwnerControlActor, Revision: paused.Revision, Key: "resume", Action: "resume"}); !errors.Is(err, ErrControlDenied) {
		t.Fatal(err)
	}
}
