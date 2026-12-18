package runstore

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func TestSchema26PausedRunKeepsControlOnUpgrade(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil || len(files) < 27 {
		t.Fatalf("missing migration: %v", err)
	}
	for index, path := range files[:26] {
		data, err := migrations.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := applyAegissMigration(ctx, conn, index+1, fmt.Sprintf("%x", sha256.Sum256(data)), string(data), nil); err != nil {
			t.Fatal(err)
		}
	}
	_, err = conn.ExecContext(ctx, `
        INSERT INTO public.projects(name, kind) VALUES ('legacy','standard');
        INSERT INTO public.tasks(project_id) VALUES (1);
        INSERT INTO public.task_revisions(project_id,task_id,revision,definition) VALUES (1,1,1,'{"goal":"old draft"}');
        INSERT INTO public.runs(project_id, task_id, task_revision, state, desired_state, revision, generation)
        VALUES(1,1,1,'paused','paused',4,2);`)
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.GetProjectRun(ctx, 1, 1)
	if err != nil || run.Mode != "execute" || run.State != "paused" || run.Generation != 2 || run.Revision != 4 || run.Round != 0 || run.More || run.Workers != 2 {
		t.Fatalf("legacy run changed: %+v %v", run, err)
	}
	if _, err := store.ClaimRunPlanning(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("claimed legacy paused run: %v", err)
	}
}

func TestAutoDeltaSurvivesPauseAndReopen(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if store != nil {
			store.Close()
		}
	}()
	if err := store.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := store.CreateProject(ctx, "rounds", "project")
	if err != nil {
		t.Fatal(err)
	}
	definition := json.RawMessage(`{"goal":"prepare then copy","workers":1,"outputs":["b.txt"]}`)
	draft, err := store.SaveProjectTask(ctx, p.ID, 0, 0, definition, "unique")
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.StartAutoTask(ctx, p.ID, definition, "unique")
	if err != nil || run.TaskID == draft.ID {
		t.Fatalf("unexpected task reuse: %+v %v", run, err)
	}
	replay, err := store.StartAutoTask(ctx, p.ID, definition, "unique")
	if err != nil || run.ID != replay.ID {
		t.Fatalf("unexpected second run: %+v %v", replay, err)
	}
	if _, err := store.StartAutoTask(ctx, p.ID, json.RawMessage(`{"goal":"changed"}`), "unique"); !errors.Is(err, ErrAegissConflict) {
		t.Fatalf("idempotency mismatch: %v", err)
	}
	c, err := store.ClaimRunPlanning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c.More = true
	first := taskplan.Step{Key: "r2.1", Operation: "write_text", Outputs: []string{"a.txt"}, Text: "abc"}
	if err = store.FinishRunPlanning(ctx, c, []taskplan.Step{first}, ""); err != nil {
		t.Fatal(err)
	}
	a, err := store.ClaimRunStep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.FinishRunStep(ctx, a, []RunArtifact{{Name: "a.txt", SHA256: strings.Repeat("a", 64), Size: 3}}, ""); err != nil {
		t.Fatal(err)
	}
	if err = store.FinishRunStep(ctx, a, nil, "late"); !errors.Is(err, ErrAegissStale) {
		t.Fatal("duplicate result was not fenced", err)
	}
	c, err = store.ClaimRunPlanning(ctx)
	if err != nil || c.Run.Feedback == "" || c.Run.Round != 1 {
		t.Fatal("lost feedback", err, c.Run)
	}
	paused, err := store.ControlQueuedRun(ctx, p.ID, run.ID, RunControl{Actor: OwnerControlActor, Revision: c.Run.Revision, Action: "pause", Key: "pause"})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.FinishRunPlanning(ctx, c, []taskplan.Step{{Key: "bad", Operation: "write_text", Outputs: []string{"b.txt"}}}, ""); !errors.Is(err, ErrAegissStale) {
		t.Fatal("accepted superseded proposal", err)
	}
	store.Close()
	store = nil
	reopened, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, err = reopened.ClaimRunPlanning(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("paused run claimed", err)
	}
	resumed, err := reopened.ControlQueuedRun(ctx, p.ID, run.ID, RunControl{Actor: OwnerControlActor, Revision: paused.Revision, Action: "resume", Key: "resume"})
	if err != nil || resumed.State != "queued" {
		t.Fatal("resume bypassed unfinished goal", resumed, err)
	}
	c, err = reopened.ClaimRunPlanning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c.Prior = []taskplan.Step{a.Step}
	delta := taskplan.Step{Key: "again", Operation: "copy", Inputs: []string{"artifact:a.txt"}, Outputs: []string{"b.txt"}}
	if err = reopened.FinishRunPlanning(ctx, c, []taskplan.Step{a.Step, delta}, ""); err != nil {
		t.Fatal(err)
	}
	b, err := reopened.ClaimRunStep(ctx)
	if err != nil || b.Step.Key == a.Step.Key || b.Step.Outputs[0] != "b.txt" || b.Run.Round != 2 {
		t.Fatal("expected delta only", b, err)
	}
}
