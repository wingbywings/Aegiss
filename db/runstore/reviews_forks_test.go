package runstore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/evaluation"
)

func planReviewFixture(t *testing.T, ctx context.Context, store *AegissStore, steps string) (Project, ProjectRun) {
	t.Helper()
	if err := store.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, "Review fixture", "project")
	if err != nil {
		t.Fatal(err)
	}
	def := json.RawMessage(`{"goal":"verified file","evaluation":{"judge":true},"steps":` + steps + `}`)
	task, err := store.SaveProjectTask(ctx, project.ID, 0, 0, def, "task")
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.CreateProjectRun(ctx, project.ID, task.ID, task.Revision, "run")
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
	run, err = store.GetProjectRun(ctx, project.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return project, run
}

func TestReviewVoteCannotReplaceRequiredProgramCheck(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	project, run := planReviewFixture(t, ctx, store, `[{"key":"output","operation":"write_text","outputs":["a.txt"],"text":"fixture"}]`)
	claim, err := store.ClaimRunStep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	file := RunArtifact{Name: "a.txt", Size: 1, SHA256: strings.Repeat("a", 64), AttemptID: claim.ID}
	if err := store.FinishRunStep(ctx, claim, []RunArtifact{file}, ""); err != nil {
		t.Fatal(err)
	}
	review, err := store.ClaimRunEvaluation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bundle := evaluation.Evidence{Version: 1, Project: project.ID, Run: run.ID, Generation: review.Generation, TaskRevision: review.TaskRevision,
		Checks:    []evaluation.Check{{Key: "required_output_signature", Passed: false, Reason: "signature missing"}},
		Artifacts: []evaluation.File{{ID: "artifact:a.txt", SHA256: file.SHA256, Size: file.Size, AttemptID: file.AttemptID, Step: "output"}}}
	votes := []evaluation.Verdict{{Judge: "fixture-a", Decision: "pass", Cites: []string{"artifact:a.txt"}, Reason: "looks acceptable"},
		{Judge: "fixture-b", Decision: "pass", Cites: []string{"artifact:a.txt"}, Reason: "looks acceptable"}}
	if err := store.PublishEvidence(ctx, review, bundle, evaluation.Policy{Judge: true}, votes); err != nil {
		t.Fatal(err)
	}
	current, err := store.GetProjectRun(ctx, project.ID, run.ID)
	if err != nil || current.State != "awaiting_input" {
		t.Fatalf("mandatory check was bypassed: %+v %v", current, err)
	}
	items, err := store.ListEvidence(ctx, project.ID, run.ID)
	if err != nil || len(items) != 1 || items[0].ProgramPassed || !items[0].JudgesPassed {
		t.Fatalf("evidence flags: %v %v", items, err)
	}
	_, err = store.ReviewEvidence(ctx, project.ID, run.ID, current.Revision, "accept",
		ReviewDecision{Evidence: items[0].Digest, Action: "accept", Note: "try to override"})
	if !errors.Is(err, ErrAegissConflict) {
		t.Fatalf("expected mandatory check conflict, got %v", err)
	}
}

func TestForkInheritsVerifiedExternalReceiptAndFencesReplay(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	project, parent := planReviewFixture(t, ctx, store, `[
		{"key":"first","operation":"write_text","outputs":["a.txt"],"text":"fixture"},
		{"key":"followup","operation":"copy","inputs":["artifact:a.txt"],"outputs":["b.txt"]}
	]`)
	old, err := store.CreateRunCheckpoint(ctx, project.ID, parent.ID, parent.Revision, "before-external")
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.ClaimRunStep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(ctx, `UPDATE public.run_attempts SET effect='external' WHERE id=$1`, first.ID); err != nil {
		t.Fatal(err)
	}
	verify := func(file RunArtifact) error {
		if ArtifactPath(project.ID, 0, file) != ArtifactPath(project.ID, parent.ID, RunArtifact{Name: "a.txt", AttemptID: first.ID}) {
			t.Fatalf("wrong inherited storage: %+v", file)
		}
		return nil
	}
	if _, err := store.ForkRun(ctx, project.ID, parent.ID, old.ID, "before", verify); !errors.Is(err, ErrAegissConflict) {
		t.Fatalf("external work replay accepted: %v", err)
	}
	if _, err := store.ReplayCheckpoint(ctx, project.ID, parent.ID, old.ID, "unsafe-legacy-replay"); !errors.Is(err, ErrAegissConflict) {
		t.Fatalf("legacy replay could repeat later external work: %v", err)
	}

	file := RunArtifact{Name: "a.txt", Size: 1, SHA256: strings.Repeat("a", 64), AttemptID: first.ID}
	if err := store.FinishRunStep(ctx, first, []RunArtifact{file}, ""); err != nil {
		t.Fatal(err)
	}
	current, err := store.GetProjectRun(ctx, project.ID, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := store.CreateRunCheckpoint(ctx, project.ID, parent.ID, current.Revision, "after-external")
	if err != nil {
		t.Fatal(err)
	}
	branch, err := store.ForkRun(ctx, project.ID, parent.ID, checkpoint.ID, "branch", verify)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := store.ListRunPlan(ctx, project.ID, branch.ID)
	if err != nil || len(plan) != 2 || plan[0].State != "succeeded" || plan[1].State != "pending" {
		t.Fatalf("fork replay or incorrect continuation: %v %v", plan, err)
	}
	artifact, err := store.GetRunArtifact(ctx, project.ID, branch.ID, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if artifact.StorageRun != parent.ID || artifact.StorageAttempt != first.ID || artifact.AttemptID == first.ID {
		t.Fatalf("bad provenance: %+v", artifact)
	}
	var effect string
	if err := pool.QueryRowContext(ctx, `SELECT effect FROM public.run_attempts WHERE id=$1`, artifact.AttemptID).Scan(&effect); err != nil || effect != "external" {
		t.Fatalf("inherited side-effect marker lost: %s %v", effect, err)
	}
	parentFollowup, err := store.ClaimRunStep(ctx)
	if err != nil || parentFollowup.Run.ID != parent.ID {
		t.Fatalf("expected parent follow-up: %+v %v", parentFollowup, err)
	}
	if _, err := pool.ExecContext(ctx, `UPDATE public.run_attempts SET effect='external' WHERE id=$1`, parentFollowup.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ForkRun(ctx, project.ID, parent.ID, checkpoint.ID, "unsafe-follow-up", verify); !errors.Is(err, ErrAegissConflict) {
		t.Fatalf("post-checkpoint external step could be replayed: %v", err)
	}
}
