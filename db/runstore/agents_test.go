package runstore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
)

func TestAgentWorkerSlotsAreScopedToRun(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, "Agent slots", "project")
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.SaveProjectTask(ctx, project.ID, 0, 0, json.RawMessage(`{"goal":"Independent files","steps":[
		{"key":"first","operation":"write_text","outputs":["a.txt"],"text":"one"},
		{"key":"second","operation":"write_text","outputs":["b.txt"],"text":"two"},
		{"key":"third","operation":"write_text","outputs":["c.txt"],"text":"three"}
	]}`), "task")
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.CreateProjectRun(ctx, project.ID, task.ID, task.Revision, "launch")
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimRunPlanning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishRunPlanning(ctx, claim, claim.Definition.Steps, ""); err != nil {
		t.Fatal(err)
	}
	first, err := store.ClaimRunStep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRunStep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRunStep(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("third concurrent Worker acquired a slot: %v", err)
	}
	if err := store.InterruptRunAttempt(ctx, first); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRunStep(ctx); err != nil {
		t.Fatal(err)
	}
	sessions, err := store.ListAgentSessions(ctx, project.ID, run.ID, 0, 10)
	if err != nil || len(sessions) != 4 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	for _, session := range sessions[1:] {
		if session.ParentID != claim.Session.ID || session.Role.Kind != "worker" || session.AttemptID == 0 || session.Role.Version != 1 {
			t.Fatalf("execution session has wrong parent or role: %+v", session)
		}
	}
}
