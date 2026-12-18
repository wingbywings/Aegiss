package execution

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

type workerDraft struct {
	Origin int64
	Goal   taskplan.Subgoal
	Role   string
	Slot   int
	Steps  []taskplan.Step
}
type workerBatch struct {
	Search  string
	Workers []workerDraft
	More    bool
	Context [32]byte
	Legacy  *legacyBatch
}

type legacyBatch struct {
	Assignment, Worker, Approval, Path, Role string
	Slot                                     int
	Sources                                  []string
}

// A fresh read must still authorize every source. Ignore fetch timestamps.
func draftContext(scope plannerScope) [32]byte {
	var sources []string
	if r := scope.Research; r != nil {
		for _, h := range r.History {
			sources = append(sources, fmt.Sprintf("%d/%d/%s/%s", h.Task, h.Run, h.Name, h.SHA))
		}
		for _, page := range r.Pages {
			sources = append(sources, page.URL+" "+page.SHA)
		}
	}
	raw, _ := json.Marshal([]any{scope.Round, scope.Hints, scope.Evidence, scope.Facts, sources})
	return sha256.Sum256(raw)
}

func (p layerPlanner) saveWorkers(list []*intent, scope plannerScope, more bool) {
	batch := workerBatch{More: more, Context: draftContext(scope), Search: scope.search}
	done := false
	for _, i := range list {
		if i.status == "stopped" {
			continue
		}
		draft := workerDraft{Goal: i.goal, Origin: i.origin}
		if i.status == "done" {
			draft.Role, draft.Slot, draft.Steps = i.session.Role.Key, i.roleSlot, i.steps
			done = true
		}
		batch.Workers = append(batch.Workers, draft)
	}
	if done {
		p.claim.WorkerDrafts, _ = json.Marshal(batch)
	}
}

// Pre-checkpoint runs have no trusted batch snapshot. Recover only a single
// worker whose exact operation the planner echoed in its final approval.
func (l legacyBatch) recover(scope plannerScope) *workerBatch {
	a, ea := decodeDecision(l.Assignment)
	w, ew := decodeDecision(l.Worker)
	d, ed := decodeDecision(l.Approval)
	if ea != nil || ew != nil || ed != nil || len(a.Workers) != 1 || len(a.Steps) > 0 || l.Path != "planner/"+a.Workers[0].Key ||
		!d.Execute || len(d.Steps) != 1 || len(w.Steps) != 1 || w.More || w.control() != "" || len(w.Workers) > 0 ||
		w.Steps[0].Capability != nil || !echoesWorker(d.Steps[0], []*intent{{status: "done", steps: w.Steps}}) {
		return nil
	}
	var refs []string
	if r := scope.Research; r != nil {
		for _, h := range r.History {
			refs = append(refs, fmt.Sprintf("#%d · Run #%d · %s · %.12s", h.Task, h.Run, h.Name, h.SHA))
		}
		for _, page := range r.Pages {
			refs = append(refs, page.Label+" · "+page.URL)
		}
	}
	for _, ref := range l.Sources {
		if !slices.Contains(refs, ref) {
			return nil
		}
	}
	return &workerBatch{Workers: []workerDraft{{Goal: a.Workers[0], Role: l.Role, Slot: l.Slot, Steps: w.Steps}}, More: a.More}
}

func (p layerPlanner) restoreWorkers(ctx context.Context, def taskplan.Definition, scope *plannerScope) (*decision, error) {
	if p.claim.RetrySeq == 0 || !p.claim.Session.Role.Allows("add_intent") {
		return nil, nil
	}
	raw, err := p.engine.Store.InterruptedWorkers(ctx, *p.claim)
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	var b workerBatch
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	if b.Search != "" {
		session := p.claim.Session
		if !def.OpenGoal() || !session.Role.Allows("search_project") {
			return nil, nil
		}
		if _, err := BoundTool(ctx, session.Role, "search_project", func() (struct{}, error) {
			return struct{}{}, p.research(ctx, session, scope, b.Search)
		}); err != nil {
			return nil, err
		}
		scope.search = b.Search
	}
	if b.Legacy != nil {
		recovered := b.Legacy.recover(*scope)
		if recovered == nil {
			return nil, nil
		}
		b = *recovered
	} else if b.Context != draftContext(*scope) {
		return nil, nil
	}
	d := decision{More: b.More}
	for j := range b.Workers {
		draft := &b.Workers[j]
		d.Workers = append(d.Workers, draft.Goal)
		if len(draft.Steps) == 0 {
			continue
		}
		if draft.Slot < 1 || draft.Slot > p.claim.Run.Workers || requestsInsteadOfDelivery(draft.Steps, draft.Goal.Goal) {
			return nil, nil
		}
		dropContextInputs(def.Inputs, d.Workers[j:j+1], scope.Research)
		draft.Steps, err = taskplan.ValidateProposalWithPrior(d.Workers[j], draft.Steps, scope.PriorOutputs)
		if err != nil {
			return nil, nil
		}
	}
	if len(d.Workers) == 0 || checkAssignment(def, d, scope.PriorOutputs) != "" {
		return nil, nil
	}
	scope.drafts = b.Workers
	return &d, nil
}
