package execution

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func TestWorkerWakeTiming(t *testing.T) {
	for _, count := range []int{0, 1, 2} {
		synctest.Test(t, func(t *testing.T) {
			events := make(chan workerDone, 3)
			events <- workerDone{item: &intent{status: "stopped"}}
			go func() {
				for i := 0; i < count; i++ {
					if i > 0 {
						time.Sleep(500 * time.Millisecond)
					}
					events <- workerDone{item: &intent{status: "done"}}
				}
			}()
			n := 0
			start := time.Now()
			trigger, err := waitForWorkers(t.Context(), events, 10*time.Minute, func(ev workerDone) error {
				if ev.item.status == "done" {
					n++
				}
				return nil
			})
			expected, delay := "worker_done", 800*time.Millisecond
			if count == 0 {
				expected, delay = "heartbeat", 10*time.Minute
			}
			if err != nil || trigger != expected || time.Since(start) != delay || n != count {
				t.Fatal(trigger, err, time.Since(start), n)
			}
		})
	}
}

func TestDecisionRetryTiming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r decisionRetry
		for index, key := range []string{"one", "two", "two"} {
			r.observe("", decision{Summary: time.Now().String(), Inspect: key}, nil)
			start := time.Now()
			ok, err := r.beforeCorrection(t.Context())
			if err != nil || ok != (index < 2) || time.Since(start) != []time.Duration{3 * time.Second, 6 * time.Second, 0}[index] {
				t.Fatal(ok, err, time.Since(start))
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		r = decisionRetry{}
		if ok, err := r.beforeCorrection(ctx); ok || err != context.Canceled {
			t.Fatal(ok, err)
		}
		if _, err := waitForWorkers(ctx, nil, time.Hour, nil); err != context.Canceled {
			t.Fatal(err)
		}
	})
}

func TestWorkerEchoAndConflicts(t *testing.T) {
	step := taskplan.Step{Key: "report", Operation: "write_text", Outputs: []string{"report.md"}, Text: "ready"}
	goal := taskplan.Subgoal{Key: "writer", Goal: "report", Outputs: step.Outputs}
	validated, err := taskplan.ValidateProposal(goal, []taskplan.Step{step})
	if err != nil {
		t.Fatal(err)
	}
	list := []*intent{{goal: goal, status: "done", steps: validated}}
	def := taskplan.Definition{Goal: "report", Outputs: step.Outputs}
	action := decision{Execute: true}
	parts, err := assembleProposals(def, nil, nil, list, &action, 1)
	if err != nil || len(parts) != 1 || len(parts[0]) != 1 {
		t.Fatal(err, parts)
	}
	merge := taskplan.Step{Key: "copy", Operation: "copy", Inputs: []string{"artifact:report.md"}, Outputs: []string{"final.md"}}
	changed := step
	changed.Text = "changed"
	for _, s := range []taskplan.Step{step, changed, merge} {
		action.Steps = []taskplan.Step{s}
		if _, err := assembleProposals(def, nil, nil, list, &action, 1); err == nil || err.Error() != "worker_delivery_required" {
			t.Fatal(err)
		}
	}
	followup := taskplan.Subgoal{Key: "merge", Goal: "combine", Outputs: merge.Outputs}
	if _, err := taskplan.ValidateProposalWithPrior(followup, []taskplan.Step{merge}, nil); err == nil {
		t.Fatal("accepted unverified input")
	}
	second, err := taskplan.ValidateProposalWithPrior(followup, []taskplan.Step{merge}, step.Outputs)
	if err != nil {
		t.Fatal(err)
	}
	combined, err := taskplan.ValidateCombined(taskplan.Definition{Outputs: merge.Outputs}, append(validated, second...))
	if err != nil || len(combined[1].After) != 1 || combined[1].After[0] != step.Key {
		t.Fatal(err, combined)
	}
}

func TestLegacyRecoveryNeedsEchoAndCurrentSources(t *testing.T) {
	prior := legacyBatch{
		Path: "planner/writer", Role: "worker", Slot: 1,
		Assignment: `{"workers":[{"key":"writer","goal":"write","outputs":["report.md"]}]}`,
		Worker:     `{"steps":[{"key":"report","operation":"write_text","outputs":["report.md"],"text":"ok"}]}`,
		Approval:   `{"execute":true,"summary":"done","steps":[{"key":"report","operation":"write_text","outputs":["report.md"],"text":"ok"}]}`,
		Sources:    []string{"#1 · Run #2 · prior.md · 0123456789ab"},
	}
	scope := plannerScope{Research: &researchContext{History: []priorDelivery{{Task: 1, Run: 2, Name: "prior.md", SHA: "0123456789abcdef"}}}}
	if prior.recover(plannerScope{}) != nil {
		t.Fatal("unavailable source")
	}
	batch := prior.recover(scope)
	if batch == nil || len(batch.Workers) != 1 || batch.Workers[0].Steps[0].Text != "ok" {
		t.Fatal("missing worker proposal")
	}
	prior.Approval = `{"execute":true,"summary":"done","steps":[{"key":"report","operation":"write_text","outputs":["report.md"],"text":"changed"}]}`
	if prior.recover(scope) != nil {
		t.Fatal("conflicting approval")
	}
}

func TestFreeSlotUsesIdleCapacity(t *testing.T) {
	first := &intent{status: "done", slot: 1}
	second := &intent{status: "running", slot: 2}
	for _, tc := range []struct {
		list        []*intent
		slots, want int
	}{
		{nil, 2, 1},
		{[]*intent{first}, 2, 2},
		{[]*intent{first}, 1, 1},
		{[]*intent{first, second}, 2, 1},
		{[]*intent{{status: "running", slot: 1}, second}, 2, 0},
		{[]*intent{{status: "running", slot: 1}}, 1, 0},
	} {
		if got := freeSlot(tc.list, tc.slots); got != tc.want {
			t.Fatalf("slots %d: got %d, want %d", tc.slots, got, tc.want)
		}
	}
}
