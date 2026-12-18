package runstore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/wingbywings/Aegiss/internal/evaluation"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func TestAegissDispatchRecoversExpiredLeaseAndFencesPause(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.SetInitialPassword(ctx, []byte("test-hash")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, "Runtime", "project")
	if err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`{"goal":"compose a file","steps":[
		{"key":"first","operation":"write_text","text":"hello","outputs":["first.txt"]},
		{"key":"second","operation":"copy","inputs":["artifact:first.txt"],"outputs":["result.txt"]}
	]}`)
	task, err := store.SaveProjectTask(ctx, project.ID, 0, 0, raw, "task")
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.CreateProjectRun(ctx, project.ID, task.ID, task.Revision, "run")
	if err != nil {
		t.Fatal(err)
	}
	planning, err := store.ClaimRunPlanning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	steps, err := taskplan.Validate(planning.Definition, planning.Definition.Steps)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishRunPlanning(ctx, planning, steps, ""); err != nil {
		t.Fatal(err)
	}

	started := make(chan StepAttempt, 2)
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			claim, err := store.ClaimRunStep(ctx)
			if err == nil {
				started <- claim
			} else if !errors.Is(err, sql.ErrNoRows) {
				t.Error(err)
			}
		})
	}
	group.Wait()
	close(started)
	var initial StepAttempt
	for claim := range started {
		if initial.ID != 0 || claim.Step.Key != "first" {
			t.Fatalf("unexpected parallel claim: %+v", claim)
		}
		initial = claim
	}
	if initial.ID == 0 {
		t.Fatal("first step was never claimed")
	}

	if _, err := pool.ExecContext(ctx, `UPDATE public.run_attempts SET lease_until = now() - interval '1 second' WHERE id = $1`, initial.ID); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.ClaimRunStep(ctx)
	if err != nil || recovered.ID == initial.ID || recovered.Step.Key != "first" {
		t.Fatalf("reclaimed attempt: %+v, %v", recovered, err)
	}
	if err := store.FinishRunStep(ctx, initial, nil, "late"); !errors.Is(err, ErrAegissStale) {
		t.Fatalf("late attempt returned %v", err)
	}
	current, err := store.GetProjectRun(ctx, project.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	paused, err := store.ControlQueuedRun(ctx, project.ID, run.ID, RunControl{Actor: OwnerControlActor, Revision: current.Revision, Action: "pause", Reason: "", Key: "pause"})
	if err != nil || paused.State != "paused" {
		t.Fatalf("pause: %+v, %v", paused, err)
	}
	if err := store.FinishRunStep(ctx, recovered, nil, "late"); !errors.Is(err, ErrAegissStale) {
		t.Fatalf("paused attempt returned %v", err)
	}
	if _, err := store.ClaimRunStep(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("claim while paused returned %v", err)
	}
	_, err = store.ControlQueuedRun(ctx, project.ID, run.ID, RunControl{Actor: OwnerControlActor, Revision: paused.Revision, Action: "resume", Reason: "", Key: "resume"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimRunStep(ctx)
	if err != nil || claim.ID == recovered.ID || claim.Step.Key != "first" {
		t.Fatalf("resume claim: %+v, %v", claim, err)
	}
	if err := store.FinishRunStep(ctx, claim, nil, ""); err == nil {
		t.Fatal("missing file receipt accepted")
	}
	digest := strings.Repeat("a", 64)
	if err := store.FinishRunStep(ctx, claim, []RunArtifact{{Name: "first.txt", SHA256: digest, Size: 5}}, ""); err != nil {
		t.Fatal(err)
	}
	claim, err = store.ClaimRunStep(ctx)
	if err != nil || claim.Step.Key != "second" {
		t.Fatalf("dependency claim: %+v, %v", claim, err)
	}
	if err := store.FinishRunStep(ctx, claim, []RunArtifact{{Name: "result.txt", SHA256: digest, Size: 5}}, ""); err != nil {
		t.Fatal(err)
	}
	verification, err := store.ClaimRunEvaluation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PublishEvidence(ctx, verification, evaluation.Evidence{Project: project.ID, Run: run.ID, Generation: verification.Generation, TaskRevision: verification.TaskRevision, Checks: []evaluation.Check{{Key: "fixture", Passed: true}}}, evaluation.Policy{}, nil); err != nil {
		t.Fatal(err)
	}
	final, err := store.GetProjectRun(ctx, project.ID, run.ID)
	if err != nil || final.State != "completed" {
		t.Fatalf("final run: %+v, %v", final, err)
	}
	var events, outbox int
	if err := pool.QueryRow(`SELECT (SELECT count(*) FROM public.run_events),(SELECT count(*) FROM public.outbox)`).Scan(&events, &outbox); err != nil || int64(events) != final.LastSeq || events != outbox {
		t.Fatalf("event counts: %d, %d, %v", events, outbox, err)
	}

	external, err := store.CreateProjectRun(ctx, project.ID, task.ID, task.Revision, "external-receipt-test")
	if err != nil {
		t.Fatal(err)
	}
	planning, err = store.ClaimRunPlanning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishRunPlanning(ctx, planning, steps, ""); err != nil {
		t.Fatal(err)
	}
	claim, err = store.ClaimRunStep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Represent a worker which dispatched a synthetic external operation and
	// lost its receipt. No external operation is executed by the test.
	if _, err := pool.ExecContext(ctx, `UPDATE public.run_attempts SET effect = 'external',
		lease_until = now() - interval '1 second' WHERE id = $1`, claim.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRunStep(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown external effect got another claim: %v", err)
	}
	blocked, err := store.GetProjectRun(ctx, project.ID, external.ID)
	if err != nil || blocked.State != "blocked" {
		t.Fatalf("external receipt state: %+v, %v", blocked, err)
	}
	if _, err := store.ControlQueuedRun(ctx, project.ID, external.ID, RunControl{Actor: OwnerControlActor, Revision: blocked.Revision, Action: "resume", Reason: "", Key: "resume"}); !errors.Is(err, ErrAegissConflict) {
		t.Fatalf("external receipt bypassed reconciliation: %v", err)
	}
	open, err := store.ListExternalReconciliation(ctx, project.ID, external.ID, 0, 16)
	if err != nil || len(open) != 1 || open[0].AttemptID != claim.ID || open[0].Decision != nil {
		t.Fatalf("pending reconciliation: %+v %v", open, err)
	}
	evidence, err := store.RegisterUpload(ctx, project.ID, "fixture-proof.txt", digest, 5)
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.CreateProject(ctx, "Other reconciliation project", "reconciliation-other")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := store.RegisterUpload(ctx, other.ID, "foreign-proof.txt", digest, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileExternalAttempt(ctx, project.ID, external.ID, claim.ID, blocked.Revision, "applied", foreign.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("accepted foreign evidence: %v", err)
	}
	if _, err := store.ReconcileExternalAttempt(ctx, project.ID, external.ID, claim.ID, blocked.Revision-1, "applied", evidence.ID); !errors.Is(err, ErrAegissStale) {
		t.Fatalf("accepted a stale run revision: %v", err)
	}
	resolved, err := store.ReconcileExternalAttempt(ctx, project.ID, external.ID, claim.ID, blocked.Revision, "applied", evidence.ID)
	if err != nil || resolved.Decision == nil || resolved.Decision.EvidenceSHA != digest {
		t.Fatalf("resolution: %+v %v", resolved, err)
	}
	if _, err := store.ReconcileExternalAttempt(ctx, project.ID, external.ID, claim.ID, blocked.Revision, "applied", evidence.ID); err != nil {
		t.Fatalf("resolution replay: %v", err)
	}
	if _, err := store.ReconcileExternalAttempt(ctx, project.ID, external.ID, claim.ID, blocked.Revision, "compensated", evidence.ID); !errors.Is(err, ErrAegissConflict) {
		t.Fatalf("changed resolution was accepted: %v", err)
	}
	reconciled, err := store.GetProjectRun(ctx, project.ID, external.ID)
	if err != nil || reconciled.LastSeq != blocked.LastSeq+1 || reconciled.State != "blocked" {
		t.Fatalf("reconciled run: %+v %v", reconciled, err)
	}
	if _, err := store.ControlQueuedRun(ctx, project.ID, external.ID, RunControl{Actor: OwnerControlActor, Revision: reconciled.Revision, Action: "resume", Key: "resume-reconciled"}); !errors.Is(err, ErrAegissConflict) {
		t.Fatalf("reconciliation silently re-enabled external execution: %v", err)
	}
	closed, err := store.ControlQueuedRun(ctx, project.ID, external.ID, RunControl{Actor: OwnerControlActor, Revision: reconciled.Revision, Action: "cancel", Key: "cancel-reconciled"})
	if err != nil || closed.State != "cancelled" {
		t.Fatalf("could not close reconciled run: %+v %v", closed, err)
	}
}
