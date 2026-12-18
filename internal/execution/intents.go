package execution

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

type intent struct {
	origin   int64
	goal     taskplan.Subgoal
	status   string
	session  db.AgentSession
	cancel   context.CancelFunc
	slot     int
	roleSlot int // The first slot chose this worker’s role.
	reported bool
	steps    []taskplan.Step
	question string
	failure  string
}
type workerDone struct {
	item  *intent
	steps []taskplan.Step
	err   error
}

func missedDecision(wait db.RunWait) bool {
	if wait.Kind != "stalled" || wait.NeedsInput {
		return false
	}
	switch wait.Reason {
	case "empty_planner_reply", "planning_alternatives_exhausted", "model_timeout", "model_transient":
		return true
	}
	return false
}

func workerGoalSummary(goal string) string {
	return TurnExcerpt(goal, func(v string) string { return v })
}

func (i *intent) view() intentView {
	v := intentView{WorkerID: i.origin, Key: i.goal.Key, Goal: i.goal.Goal, Outputs: i.goal.Outputs, Status: i.status, Question: i.question, Failure: i.failure}
	for _, step := range i.steps {
		text := step.Key + " · " + step.Operation + " → " + strings.Join(step.Outputs, ", ")
		if step.Text != "" {
			text += " · " + TurnExcerpt(step.Text, func(s string) string { return s })
		}
		v.Results = append(v.Results, text)
	}
	return v
}

func echoesWorker(candidate taskplan.Step, list []*intent) bool {
	if candidate.Capability != nil || candidate.Skill != nil {
		return false
	}
	for _, item := range list {
		if item.status != "done" {
			continue
		}
		for _, step := range item.steps {
			if step.Key == candidate.Key && step.Skill == nil && slices.Equal(candidate.After, step.After) &&
				taskplan.SameActions([]taskplan.Step{candidate}, []taskplan.Step{step}) {
				return true
			}
		}
	}
	return false
}

// Check the combined proposal before closing any worker session. Preserve
// each worker's original keys and dependencies for inspection and retries.
func assembleProposals(def taskplan.Definition, prior, rejected []taskplan.Step, list []*intent, action *decision, round int) ([][]taskplan.Step, error) {
	used := map[string]bool{}
	for _, step := range prior {
		used[step.Key] = true
	}
	parts := make([][]taskplan.Step, len(list))
	var steps []taskplan.Step
	for j, item := range list {
		if item.status == "stopped" {
			continue
		}
		if item.status != "done" {
			return nil, stalled("active_intents")
		}
		part := slices.Clone(item.steps)
		for k := range part {
			part[k].After = slices.Clone(part[k].After)
		}
		scopeWorkerKeys(part, used)
		parts[j] = part
		steps = append(steps, part...)
	}
	if len(action.Steps) > 0 {
		return nil, stalled("worker_delivery_required")
	}
	if len(rejected) > 0 && taskplan.SameActions(rejected, steps) {
		return nil, stalled("unchanged_rejected_proposal")
	}
	if action.More {
		if round >= db.MaxRounds {
			return nil, stalled("round_limit_reached")
		}
		if issue := checkAssignment(def, decision{More: true, Steps: steps}, stepOutputs(prior)); issue != "" {
			return nil, stalled(issue)
		}
		def.Outputs, def.Criteria = nil, nil
	}
	if _, err := taskplan.ValidateCombined(def, slices.Concat(prior, steps)); err != nil {
		return nil, fmt.Errorf("incompatible_worker_proposals: %.300s", err)
	}
	return parts, nil
}

func (p layerPlanner) workerSlots() int {
	if p.profile.Workflow == "serial" {
		return 1
	}
	return max(1, min(2, p.claim.Run.Workers))
}

// Balance execution slots without treating a slot as an identity.
func freeSlot(list []*intent, slots int) int {
	type usage struct {
		busy  bool
		count int
	}
	load := make([]usage, slots+1)
	for _, item := range list {
		if item.slot == 0 || item.slot > slots || item.status == "stopped" || item.status == "open" {
			continue
		}
		load[item.slot].count++
		if item.status == "running" {
			load[item.slot].busy = true
		}
	}
	best := 0
	for slot := 1; slot <= slots; slot++ {
		if !load[slot].busy && (best == 0 || load[slot].count < load[best].count) {
			best = slot
		}
	}
	return best
}

// A single owner mutates the intent list. Workers post completion events and
// never publish files. A cancelled intent cannot contribute a late result.
func (p layerPlanner) coordinate(ctx context.Context, parent db.AgentSession, def taskplan.Definition, d *decision, scope *plannerScope, rejected []taskplan.Step) (result []taskplan.Step, resultErr error) {
	run := p.claim.Run
	slots := p.workerSlots()
	var group sync.WaitGroup
	work, cancel := context.WithCancel(ctx)

	events := make(chan workerDone, slots)
	var list, queue []*intent
	defer func() {
		cancel()
		group.Wait()
		var wait *PlanningWait
		if errors.As(resultErr, &wait) && wait.Wait.Kind == "stalled" && !wait.Wait.NeedsInput {
			p.saveWorkers(list, *scope, d.More)
		}
	}()
	byKey := map[string]*intent{}
	pages := &pageOwners{assigned: make(map[string]int64)}
	add := func(goals []taskplan.Subgoal) error {
		if len(goals) == 0 {
			return stalled("invalid_worker_scope")
		}
		dropContextInputs(def.Inputs, goals, scope.Research)
		next := decision{More: d.More, Steps: d.Steps}
		for _, i := range list {
			if i.status != "stopped" {
				next.Workers = append(next.Workers, i.goal)
			}
		}
		next.Workers = append(next.Workers, goals...)
		if issue := checkAssignment(def, next, scope.PriorOutputs); issue != "" {
			return stalled(issue)
		}
		for _, g := range goals {
			if byKey[g.Key] != nil {
				return stalled("duplicate_intent_key")
			}
		}
		for _, g := range goals {
			i := &intent{goal: g, status: "open"}
			if len(list) < len(scope.drafts) {
				i.origin = scope.drafts[len(list)].Origin
			}
			worker, err := p.engine.Store.QueueWorker(ctx, *p.claim, g, workerGoalSummary(g.Goal), i.origin)
			if err != nil {
				return err
			}
			i.session = worker
			pages.reserve(g.Goal, worker.ID)
			if i.origin == 0 {
				i.origin = worker.ID
			}
			list = append(list, i)
			queue = append(queue, i)
			byKey[g.Key] = i
		}
		return nil
	}
	if err := add(d.Workers); err != nil {
		return nil, err
	}

	start := func(i *intent, slot int) error {
		g := i.goal
		worker, err := p.engine.Store.ActivateWorker(ctx, *p.claim, i.session, slot, false)
		if err != nil {
			return err
		}
		if i.roleSlot == 0 {
			i.roleSlot = slot
		}
		call, stop := context.WithCancel(work)
		i.cancel, i.session, i.slot, i.status = stop, worker, slot, "running"
		research := scope.Research
		round := scope.Round
		facts, prior := scope.Facts, scope.PriorOutputs
		group.Go(func() {
			hints, err := p.sessionHints(call, worker)
			var steps []taskplan.Step
			assignment := taskplan.Definition{Goal: g.Goal, Constraints: def.Constraints, Inputs: g.Inputs, Outputs: g.Outputs, AllowModelRead: def.AllowModelRead}
			for err == nil {
				steps, err = p.workerPlan(call, worker, assignment, g, plannerScope{pages: pages, Hints: hints, Round: round, Research: research, Facts: facts, PriorOutputs: prior})
				// A message can arrive while the model is preparing a proposal.
				// Let the same worker apply it before forwarding stale work.
				var wait *PlanningWait
				if err != nil && (!errors.As(err, &wait) || !wait.Wait.NeedsInput) {
					break
				}
				latest, readErr := p.sessionHints(call, worker)
				if readErr != nil {
					err = readErr
					break
				}
				if len(latest) == 0 || slices.Equal(hints, latest) {
					break
				}
				hints, err = latest, nil
			}
			select {
			case events <- workerDone{i, steps, err}:
			case <-work.Done():
			}
		})
		return nil
	}
	// The queue is FIFO; only the execution slot is reused. A corrected
	// worker keeps its inbox and original proposal position.
	pump := func() error {
		for len(queue) > 0 {
			i := queue[0]
			if i.status != "open" {
				queue = queue[1:]
				continue
			}
			slot := freeSlot(list, slots)
			if slot == 0 {
				break
			}
			queue = queue[1:]
			if err := start(i, slot); err != nil {
				return err
			}
		}
		return nil
	}
	settle := func(ev workerDone) error {
		i := ev.item
		i.cancel()
		if i.status == "stopped" {
			return nil
		}
		if ev.err != nil {
			var wait *PlanningWait
			if !errors.As(ev.err, &wait) {
				return ev.err
			}
			if !wait.Wait.NeedsInput {
				// A failed proposal belongs to this intent. Never convert host
				// gates (permissions, integrity, lease or model availability)
				// into a chance to bypass them by assigning another worker.
				if missedDecision(wait.Wait) || wait.Wait.Reason == "invalid_worker_proposal" || wait.Wait.Reason == "browser_session_failed" {
					i.status, i.failure = "blocked", wait.Wait.Reason
					return nil
				}
				return ev.err
			}
			i.question = wait.Wait.Reason
			i.status = "waiting"
			return nil
		}
		i.steps, i.status = ev.steps, "done"
		return nil
	}
	idle := 0
	finish := func(ev workerDone) error {
		if err := settle(ev); err != nil {
			return err
		}
		if ev.item.status != "stopped" {
			if !ev.item.reported {
				idle = 0
				ev.item.reported = true
			}
			if err := p.engine.Store.SetWorkerState(ctx, *p.claim, ev.item.session, ev.item.status, ""); err != nil {
				return err
			}
		}
		return pump()
	}
	w := &workState{More: d.More}
	scope.Work = w
	scope.State = &planningState{Role: "planner", WorkerSlots: slots, Pending: missingOutputs(def.Outputs, p.claim.Prior)}
	prompt := def
	prompt.Workers = 0
	wait := len(scope.drafts) == 0
	for j, draft := range scope.drafts {
		if len(draft.Steps) == 0 {
			wait = true
			continue
		}
		i := list[j]
		worker, err := p.engine.Store.ActivateWorker(ctx, *p.claim, i.session, draft.Slot, true)
		if err != nil {
			return nil, err
		}
		if worker.Role.Key != draft.Role {
			return nil, stalled("delegated_role_unavailable")
		}
		if err := checkSteps(worker.Role, draft.Steps); err != nil {
			return nil, err
		}
		if err := p.engine.Store.RecordReportProgress(ctx, *p.claim, worker, "proposal.recovered", worker.Path); err != nil {
			return nil, err
		}
		i.steps, i.session, i.slot, i.status = draft.Steps, worker, draft.Slot, "done"
		i.roleSlot, i.reported = draft.Slot, true
		i.cancel = func() {}
	}
	if !wait {
		scope.State.Trigger = "worker_recovered"
	}
	// Only the first report from each new worker resets the idle guard.
	for wake := 1; idle < 32; wake++ {
		idle++
		if err := pump(); err != nil {
			return nil, err
		}
		if wait {
			if !slices.ContainsFunc(list, func(i *intent) bool { return i.status == "running" }) {
				return nil, stalled("no_active_intents")
			}
			trigger, err := waitForWorkers(ctx, events, PlannerHeartbeat, finish)
			if err != nil {
				return nil, err
			}
			scope.State.Trigger = trigger
		}
		hints, err := p.sessionHints(ctx, parent)
		if err != nil {
			return nil, err
		}
		scope.Hints = hints
		w.Wake, w.Intents = wake, nil
		for _, i := range list {
			w.Intents = append(w.Intents, i.view())
		}
		var action decision
		var parts [][]taskplan.Step
		scope.State.retry = decisionRetry{}
		scope.State.ProposedQuestion = ""
		scope.State.Issues = nil
		scope.Feedback = run.Feedback
		for attempt := 1; attempt <= maxDecisionAttempts; attempt++ {
			if ok, waitErr := scope.State.beginAttempt(ctx, attempt); waitErr != nil {
				return nil, waitErr
			} else if !ok {
				break
			}
			action, err = p.turn(ctx, parent, prompt, scope, false)
			if err == nil {
				// Validate additions before mutating the current batch. A bad
				// key or output is correctable without discarding sibling work.
				switch action.control() {
				case "add_intent":
					err = add(action.Workers)
					var waitErr *PlanningWait
					if err != nil && !errors.As(err, &waitErr) {
						return nil, err
					}
				case "execute_plan":
					parts, err = assembleProposals(def, p.claim.Prior, rejected, list, &action, scope.Round)
				}
				if err != nil {
					scope.correct(err.Error(), run.Feedback)
					continue
				}
				break
			}
			var failed *PlanningWait
			if !errors.As(err, &failed) {
				return nil, err
			}
			if scope.State.reviewInput(failed.Wait) {
				continue
			}
			// A missed planning round must not cancel productive workers.
			// Their next completion (or heartbeat) supplies a fresh decision.
			if missedDecision(failed.Wait) {
				break
			}
			if failed.Wait.Kind != "format" {
				return nil, err
			}
			scope.correct(failed.Wait.Reason, run.Feedback)
		}
		if err != nil {
			if (w.has("open") || w.has("running")) && parent.Role.Allows("wait_work") {
				wait = true
				continue
			}
			return nil, stalled(err.Error())
		}
		w.Summary, w.Detail = action.Summary, nil
		wait = false
		scope.State.Trigger = "intent_changed"
		switch action.control() {
		case "get_worker_output":
			w.Detail = slices.Clone(byKey[action.Inspect].steps)
			remaining := 12000
			for j, s := range w.Detail {
				raw := []rune(s.Text)
				n := min(len(raw), remaining)
				w.Detail[j].Text = string(raw[:n])
				remaining -= n
			}
			scope.State.Trigger = "worker_output"
		case "wait_work", "add_intent":
			wait = true
		case "kill_work", "steer_work":
			i := byKey[action.Kill+action.Steer]
			queued := i.status == "open"
			if i.status == "running" {
				// Drain the superseded call before recycling its slot. Never
				// accept its result as the answer to a corrected goal.
				i.cancel()
				for i.status == "running" {
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case ev := <-events:
						if ev.item == i {
							i.status = "stopped"
						} else if err := finish(ev); err != nil {
							return nil, err
						}
					}
				}
			}
			if action.Kill != "" {
				if err := p.engine.Store.StopIntent(ctx, *p.claim, i.session); err != nil {
					return nil, err
				}
				i.status = "stopped"
				continue
			}
			i.goal.Goal = action.Goal
			pages.reserve(action.Goal, i.session.ID)
			i.steps, i.question, i.failure, i.status = nil, "", "", "open"
			if err := p.engine.Store.SetWorkerState(ctx, *p.claim, i.session, "open", workerGoalSummary(action.Goal)); err != nil {
				return nil, err
			}
			if !queued {
				queue = append(queue, i)
			}
			wait = true
		case "execute_plan":
			d.More = action.More
			var steps []taskplan.Step
			for j, part := range parts {
				if part == nil {
					continue
				}
				if err := p.engine.Store.SubmitAgentProposal(ctx, *p.claim, list[j].session, part); err != nil {
					return nil, err
				}
				steps = append(steps, part...)
			}
			return steps, nil
		default:
			return nil, stalled("invalid_intent_decision")
		}
	}
	return nil, stalled("planner_idle_limit")
}
