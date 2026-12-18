package execution

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

// Each turn produces a validated decision. Browser observations stay in the
// current decision loop. Only file operations become persistent execution steps.
type decision struct {
	Browser  *browserCommand    `json:"browser,omitempty"`
	Summary  string             `json:"summary,omitempty"`
	Execute  bool               `json:"execute,omitempty"`
	WaitWork bool               `json:"wait_work,omitempty"`
	Kill     string             `json:"kill,omitempty"`
	Steer    string             `json:"steer,omitempty"`
	Goal     string             `json:"goal,omitempty"`
	Inspect  string             `json:"inspect,omitempty"`
	Search   string             `json:"search,omitempty"`
	Read     []string           `json:"read,omitempty"`
	Workers  []taskplan.Subgoal `json:"workers,omitempty"`
	Steps    []taskplan.Step    `json:"steps,omitempty"`
	More     bool               `json:"more,omitempty"`
	Wait     string             `json:"wait,omitempty"`
}

func stalled(reason string) error { return &PlanningWait{db.RunWait{Kind: "stalled", Reason: reason}} }

const maxDecisionAttempts = 3

// Reconsider one proposed question within the existing correction allowance.
// A second request is authoritative. A real host gate always takes priority.
func (s *planningState) reviewInput(wait db.RunWait) bool {
	if wait.Kind != "stalled" || !wait.NeedsInput || wait.Reason == "" || s.ProposedQuestion != "" || s.Attempt >= maxDecisionAttempts {
		return false
	}
	s.ProposedQuestion = wait.Reason
	s.Trigger = "input_review"
	return true
}

func (p layerPlanner) autonomous(ctx context.Context, session db.AgentSession, def taskplan.Definition) ([]taskplan.Step, error) {
	run := p.claim.Run
	if run.Round >= db.MaxRounds {
		return nil, stalled("round_limit_reached")
	}
	plan, err := p.engine.Store.ListRunPlan(ctx, run.ProjectID, run.ID)
	if err != nil {
		return nil, err
	}
	for _, s := range plan {
		if s.State != "succeeded" {
			return nil, stalled("unresolved_prior_step")
		}
		p.claim.Prior = append(p.claim.Prior, s.Step)
	}
	if !session.Role.Allows("add_intent") {
		return nil, stalled("tool_denied: add_intent")
	}
	if def.IsReport() {
		return p.comparison(ctx, session, def)
	}
	scope, err := p.scope(ctx, run.ProjectID, def, p.claim.Prior)
	if err != nil {
		return nil, err
	}
	if def.App != nil {
		return nil, errors.New("app verifier retired")
	}
	scope.Round, scope.Feedback = run.Round+1, run.Feedback
	var rejected []taskplan.Step
	if run.Feedback != "" {
		rejected, err = p.engine.Store.RejectedPlan(ctx, run)
		if err != nil {
			return nil, err
		}
		for _, s := range rejected {
			s.Capability = nil
			s.Text = ""
			scope.Rejected = append(scope.Rejected, s)
		}
	}
	scope.Facts, err = p.engine.Store.ListRunArtifacts(ctx, run.ProjectID, run.ID)
	if err != nil {
		return nil, err
	}
	if p.engine.Memory != nil && session.Role.Allows("recall_memory") {
		scope.Memory, err = BoundTool(ctx, session.Role, "recall_memory", func() ([]db.Memory, error) { return p.engine.Memory.Recall(ctx, run, def.Goal) })
		if err != nil {
			return nil, err
		}
	}
	if def.OpenGoal() && session.Role.Allows("search_project") {
		if _, err := BoundTool(ctx, session.Role, "search_project", func() (struct{}, error) { return struct{}{}, p.research(ctx, session, &scope, "") }); err != nil {
			return nil, err
		}
	}
	// A planner can flag its one report as intermediate even when the
	// worker already covered the entire open goal. Prove it before assigning
	// another writer to the same file. Missing coverage takes the rework path.
	if def.OpenGoal() && run.Feedback == "intermediate_results_ready" && len(def.Outputs) == 0 &&
		len(plan) == 1 && plan[0].Intermediate && plan[0].Operation == "write_text" && len(scope.Facts) == 1 && scope.Facts[0].StepKey == plan[0].Key {
		if err := p.pinResearch(ctx, scope); err != nil {
			return nil, err
		}
		p.claim.ReviewExisting = true
		return p.claim.Prior, nil
	}
	scope.ProfileGuidance = p.profile.Guidance
	prompt := def
	// The input uses a slot count. Only the output uses workers as an array.
	prompt.Workers = 0
	prompt.Outputs = missingOutputs(def.Outputs, p.claim.Prior)
	var restored *decision
	scope.State, err = p.planningState(ctx, def)
	if err != nil {
		return nil, err
	}
	restored, err = p.restoreWorkers(ctx, def, &scope)
	if err != nil {
		return nil, err
	}
	last := "invalid_plan"
	for attempt := 0; attempt < maxDecisionAttempts; attempt++ {
		if ok, waitErr := scope.State.beginAttempt(ctx, attempt+1); waitErr != nil {
			return nil, waitErr
		} else if !ok {
			break
		}
		var d decision
		if restored != nil {
			d = *restored
			restored = nil
		} else {
			d, err = p.turn(ctx, session, prompt, &scope, false)
		}
		if err != nil {
			var wait *PlanningWait
			if !errors.As(err, &wait) {
				return nil, err
			}
			if scope.State.reviewInput(wait.Wait) {
				continue
			}
			if wait.Wait.Kind != "format" {
				return nil, err
			}
			last = wait.Wait.Reason
			scope.correct(last, run.Feedback)
			continue
		}
		if def.OpenGoal() && requestsInsteadOfDelivery(d.Steps, def.Goal+" "+def.Description) {
			last = "request_is_not_delivery"
			scope.correct(last, run.Feedback)
			continue
		}
		if scope.State.IntentOnly && len(d.Steps) > 0 {
			last = "delegate_required"
			scope.correct(last, run.Feedback)
			continue
		}
		dropContextInputs(def.Inputs, d.Workers, scope.Research)
		if last = checkAssignment(def, d, scope.PriorOutputs); last != "" {
			scope.correct(last, run.Feedback)
			continue
		}
		if d.More && scope.Round == db.MaxRounds {
			last = "round_limit_reached"
			scope.correct(last, run.Feedback)
			continue
		}
		if len(d.Workers) > 0 {
			proposals, err := p.coordinate(ctx, session, def, &d, &scope, rejected)
			if err != nil {
				return nil, err
			}
			d.Steps = proposals
			if d.More && scope.Round >= db.MaxRounds {
				return nil, stalled("round_limit_reached")
			}

		}
		if len(d.Steps) == 0 {
			return nil, stalled("planning_alternatives_exhausted")
		}
		if len(rejected) > 0 && taskplan.SameActions(rejected, d.Steps) {
			if len(d.Workers) > 0 {
				return nil, stalled("unchanged_rejected_proposal")
			}
			last = "unchanged_rejected_proposal"
			scope.correct(last, run.Feedback)
			continue
		}
		target := def
		if d.More {
			for _, name := range stepOutputs(d.Steps) {
				if slices.Contains(def.Outputs, name) {
					return nil, stalled("intermediate_overwrites_delivery")
				}
			}
			target.Outputs = nil
			target.Criteria = nil
		}
		steps, err := taskplan.ValidateCombined(target, append(slices.Clone(p.claim.Prior), d.Steps...))
		if err == nil {
			if p.profile.Workflow == "serial" && len(p.claim.Prior) == 0 {
				steps, err = p.profile.ApplyWorkflow(target, steps)
			}
			if err == nil && !d.More {
				if pinErr := p.pinResearch(ctx, scope); pinErr != nil {
					return nil, pinErr
				}
			}
			p.claim.More = d.More
			return steps, err
		}
		if len(d.Workers) > 0 {
			return nil, stalled("incompatible_worker_proposals")
		}
		last = "invalid_plan"
		scope.State.retry.pending = true
		scope.Feedback = fmt.Sprintf("Correction %d: Invalid plan: %.300s", attempt+1, err.Error())
	}
	return nil, stalled(last)
}

func (p layerPlanner) workerPlan(ctx context.Context, worker db.AgentSession, assignment taskplan.Definition, goal taskplan.Subgoal, scope plannerScope) ([]taskplan.Step, error) {
	scope.State = &planningState{Role: "worker", Trigger: "delegation", Pending: goal.Outputs}
	for attempt := 0; attempt < maxDecisionAttempts; attempt++ {
		if ok, waitErr := scope.State.beginAttempt(ctx, attempt+1); waitErr != nil {
			return nil, waitErr
		} else if !ok {
			break
		}
		part, err := p.turn(ctx, worker, assignment, &scope, true)
		if err != nil {
			var wait *PlanningWait
			if !errors.As(err, &wait) {
				return nil, err
			}
			if scope.State.reviewInput(wait.Wait) {
				continue
			}
			if wait.Wait.Kind != "format" {
				return nil, err
			}
			scope.correct(wait.Wait.Reason, "")
			continue
		}
		if requestsInsteadOfDelivery(part.Steps, goal.Goal) {
			scope.correct("request_is_not_delivery", "")
			continue
		}
		proposal, err := taskplan.ValidateProposalWithPrior(goal, part.Steps, scope.PriorOutputs)
		if err == nil {
			return proposal, nil
		}
		scope.State.retry.pending = true
		scope.Feedback = fmt.Sprintf("Correction %d: %.300s. Only generate the assigned output names.", attempt+1, err.Error())
	}
	return nil, stalled("invalid_worker_proposal")
}

func (p layerPlanner) turn(ctx context.Context, session db.AgentSession, def taskplan.Definition, scope *plannerScope, worker bool) (decision, error) {
	if (worker && session.Role.Kind != "worker") || (!worker && session.Role.Kind != "planner") {
		return decision{}, stalled("invalid_agent_role")
	}
	var browser *cliSession
	defer func() {
		if browser != nil {
			_ = browser.close(nil)
		}
		scope.Browser = nil
	}()
	project := p.claim.Run.ProjectID
	// One follow-up per empty stretch. Only an actual read permits a second.
	for {
		models := p.taskModels(ctx, session.Role)
		if len(models) == 0 {
			if p.engine.Planner == nil && len(p.engine.PlanningModels) == 0 {
				return decision{}, errors.New("supply an explicit file plan or configure an Aegiss planner")
			}
			return decision{}, &PlanningWait{db.RunWait{Kind: "model", Reason: "required_model_unavailable"}}
		}
		skill, err := p.planningSkill(ctx, project, session.Role, def)
		if err != nil {
			return decision{}, err
		}
		payload, redact, err := p.engine.planningPayload(ctx, project, def, skill, *scope)
		if err != nil {
			return decision{}, err
		}
		req := makePlannerRequest(payload)
		req.System[0] = decisionPrompt(worker)
		req.Tools = decisionTools(worker, def.AllowModelRead && len(scope.Read) == 0 && len(def.Inputs)+len(scope.Facts) > 0, def.Inputs...)
		role := session.Role
		if scope.Work != nil {
			req.System = []string{workPrompt, evidenceRole}
			req.Tools = workTools(role, scope.Work, def.Inputs)
		}
		req.System = append(req.System, autonomyPrompt)
		if scope.State.ProposedQuestion != "" {
			req.System = append(req.System, inputReviewPrompt)
		}
		if guide := scope.State.guidance(); guide != "" {
			req.System = append(req.System, guide)
		}
		if scope.Research != nil {
			req.System = append(req.System, researchPrompt)
		}
		if !worker && len(def.Inputs) == 0 {
			req.System = append(req.System, "本任务没有上传附件。每个 Worker 的 input_versions 必须为 []。已提供的项目成果和公开页面直接从 research_context 读取。不要要求 Worker 等待同批其他 Worker 或读取尚未生成的文件。")
		}
		if !worker && session.Role.Allows("search_project") && def.OpenGoal() && (scope.Research == nil || !scope.Research.Searched) && (scope.Work == nil || scope.Work.needsResearch()) {
			req.Tools = append(req.Tools, lookupTool)
			req.System = append(req.System, "如果原始资料不足，可调用一次 search_project 补查同项目相关成果与已授权的官网资料。参数为 search，填写主题关键词。已经有完整资料时直接委派。")
		}
		if scope.Work == nil {
			req.Tools = scopedTools(role, req.Tools)
		}
		if def.Skill != nil && p.skill.builtin {
			req.Tools = slices.DeleteFunc(req.Tools, func(t llm.ToolSchema) bool {
				return t.Name != "write_text" && t.Name != "request_input" && t.Name != "read_files"
			})
		}
		if worker && scope.Work == nil && (browser == nil || (browser.actions < maxBrowserActions && browser.consecutiveFailures < maxConsecutiveBrowserFailures)) &&
			p.engine.browserEnabled(ctx, project, role) {
			req.Tools = append(req.Tools, browserTool(browser != nil))
			if p.engine.BrowserSite == nil {
				req.System = append(req.System, publicBrowserPrompt)
			} else {
				req.System = append(req.System, browserPrompt)
			}
		}
		if hasTool(req.Tools, "add_intent") {
			req.System = append(req.System, workerQueuePrompt)
			if scope.Work == nil {
				req.System = append(req.System, parallelIntentPrompt)
			} else {
				req.System = append(req.System, parallelWakePrompt)
			}

		}
		if len(req.Tools) == 0 {
			return decision{}, stalled("no_visible_tools")
		}
		scopePrompt(&req, role)

		read, empty := false, false
		formatIssue, failure := "", ""
		for modelIndex, model := range models {
			reply, err := p.recordedCall(ctx, session, model, req, payload, redact, modelIndex == len(models)-1)
			if errors.Is(err, errModelUnavailable) {
				failure = modelFailureReason(err)
				continue
			}
			if err != nil {
				return decision{}, err
			}
			if err := p.recordGuidance(ctx, session, skill, payload); err != nil {
				return decision{}, err
			}
			if err = p.engine.Store.MarkContext(ctx, *p.claim, session, scope.Hints); err != nil {
				return decision{}, err
			}
			if strings.TrimSpace(reply) == "" || (len(models) == 1 && strings.TrimSpace(reply) == "[]") {
				empty = true
				continue
			}
			d, parseErr := decodeDecision(reply)
			scope.State.retry.observe(reply, d, parseErr)
			if parseErr != nil {
				formatIssue = parseErr.Error()
				if issue := decisionIssue(reply, formatIssue); issue != formatIssue {
					scope.State.Issues = append(scope.State.Issues, issue)
				}
				continue
			}
			if !worker && (len(d.Steps) > 0 || d.Browser != nil) {
				formatIssue = "delegate_required"
				continue
			}
			if scope.Work != nil {
				if !validControl(d, req.Tools, role, scope.Work) {
					formatIssue = "invalid_tool"
					continue
				}
				if d.Wait == "" && d.Search == "" {
					if d.Execute && !hasMoreField(reply) {
						d.More = scope.Work.More
					}
					return d, nil
				}
			}
			if len(d.Read) > 0 && len(scope.Read) > 0 {
				return decision{}, &PlanningWait{db.RunWait{Kind: "format", Reason: "invalid_read_request"}}
			}
			// A filename in input:<id> cannot identify an upload. Correct the
			// proposal without opening a file or changing read permissions.
			if slices.ContainsFunc(d.Read, func(ref string) bool {
				id, input := strings.CutPrefix(ref, "input:")
				_, err := strconv.ParseInt(id, 10, 64)
				return input && err != nil
			}) {
				formatIssue = "invalid_upload_reference"
				continue
			}
			if len(d.Read) > 0 && !hasTool(req.Tools, "read_files") {
				return decision{}, stalled("model_read_permission_or_limit")
			}
			if !allowedDecision(d, req.Tools) {
				formatIssue = "invalid_tool"
				continue
			}
			if d.Browser != nil {
				action := *d.Browser
				if (browser == nil) != (action.Command == "open") || !p.engine.browserEnabled(ctx, project, role) {
					formatIssue = "invalid_browser_action"
					continue
				}
				if action.Command == "open" && p.engine.BrowserSite == nil && action.URL == "" {
					action.URL = taskBrowserURL(def.Goal, def.Description, p.claim.Definition.Goal, p.claim.Definition.Description)
					if action.URL == "" {
						formatIssue = "missing_browser_url"
						continue
					}
				}
				observation, err := p.browserStep(ctx, session, scope, &browser, action)
				if err != nil {
					return decision{}, err
				}
				scope.Browser = observation
				scope.State.Trigger = "browser_result"
				read = true
				break
			}
			if d.Search != "" {
				if worker || !def.OpenGoal() || scope.Research != nil && scope.Research.Searched || utf8.RuneCountInString(d.Search) > 180 || strings.TrimSpace(d.Search) == "" {
					formatIssue = "invalid_search_request"
					continue
				}
				if _, err := BoundTool(ctx, role, "search_project", func() (struct{}, error) { return struct{}{}, p.research(ctx, session, scope, d.Search) }); err != nil {
					return decision{}, err
				}
				scope.search = d.Search
				scope.State.Trigger = "project_results"
				read = true
				break
			}
			if d.Wait != "" {
				question := strings.TrimSpace(d.Wait)
				if !validInputQuestion(question) {
					formatIssue = "invalid_input_question"
					continue
				}
				return decision{}, &PlanningWait{db.RunWait{Kind: "stalled", NeedsInput: true, Reason: question}}
			}
			if len(d.Read) > 0 {
				scope.Read, err = BoundTool(ctx, role, "read_files", func() (map[string]string, error) { return p.excerpts(ctx, def, *scope, d.Read) })
				if err != nil {
					return decision{}, err
				}
				read = true
				scope.State.Trigger = "read_results"
				break
			}
			if worker && (len(d.Workers) > 0 || d.More) {
				formatIssue = "worker_delegation"
				continue
			}
			if len(d.Steps)+len(d.Workers) > 0 {
				return d, nil
			}
			// A legacy empty array means this provider has no proposal.
			// Exhaust the chain once rather than repeatedly billing that answer.
			if strings.TrimSpace(reply) != "[]" {
				formatIssue = "empty_decision"
			}
		}
		if read {
			continue
		}
		if empty {
			if scope.State.Trigger == "empty_followup" || scope.State.Nudges >= 2 {
				return decision{}, stalled("empty_planner_reply")
			}
			scope.State.Nudges++
			scope.State.Trigger = "empty_followup"
			scope.State.Issues = append(scope.State.Issues, "empty_reply")
			continue
		}
		if formatIssue != "" {
			return decision{}, &PlanningWait{db.RunWait{Kind: "format", Reason: formatIssue}}
		}
		if failure != "" {
			return decision{}, stalled(failure)
		}
		break
	}
	return decision{}, stalled("planning_alternatives_exhausted")
}

func (p layerPlanner) excerpts(ctx context.Context, def taskplan.Definition, scope plannerScope, refs []string) (map[string]string, error) {
	if !def.AllowModelRead || len(refs) > 8 {
		return nil, stalled("model_read_permission_or_limit")
	}
	run := p.claim.Run
	inputs, err := p.engine.Store.ListRunInputVersions(ctx, run.ProjectID, run.ID)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, ref := range refs {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var data []byte
		if id, ok := strings.CutPrefix(ref, "input:"); ok && slices.Contains(def.Inputs, id) {
			for _, input := range inputs {
				if strconv.FormatInt(input.ID, 10) != id {
					continue
				}
				_, path, err := p.engine.Store.GetProjectUpload(ctx, run.ProjectID, input.ID)
				if err != nil {
					return nil, err
				}
				data, err = ReadProjectUpload(p.engine.DataDir, run.ProjectID, path, input, taskplan.MaxBytes)
				if err != nil {
					return nil, stalled("input_digest_mismatch")
				}
			}
		} else {
			for _, artifact := range scope.Facts {
				if ref == "artifact:"+artifact.Name {
					data, err = ReadArtifact(p.engine.DataDir, run.ProjectID, run.ID, artifact)
					if err != nil {
						return nil, stalled("artifact_digest_mismatch")
					}
				}
			}
		}
		if data == nil || !utf8.Valid(data) || slices.Contains(data, byte(0)) {
			return nil, stalled("unavailable_text_reference")
		}
		out[ref] = strings.ToValidUTF8(string(data[:min(len(data), 3000)]), "")
	}
	return out, nil
}
