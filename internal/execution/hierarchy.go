package execution

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/evolution"
	"github.com/wingbywings/Aegiss/internal/modelprovider"
	"github.com/wingbywings/Aegiss/internal/taskplan"
	"github.com/wingbywings/Aegiss/llmhttp"
	"github.com/wingbywings/Aegiss/llmrec"
)

type PlanningModel struct {
	InstanceModelID string
	ProfileID       int64
	ProfileName     string
	ModelID         string
	Format          string
	Provider        llm.Provider
	Name            string
	Price           db.ModelPricing
	Excluded        bool
	Priority        int
	IsDefault       bool
	Stream          bool
	MaxTokens       int
	WindowK         int
}

type PlanningWait struct{ Wait db.RunWait }

func (p *PlanningWait) Error() string { return p.Wait.Reason }

type plannerScope struct {
	pages                *pageOwners
	offeredPage, rebuilt bool

	Browser         *browserObservation `json:"browser_result,omitempty"`
	drafts          []workerDraft
	search          string
	Work            *workState         `json:"worker_state,omitempty"`
	Research        *researchContext   `json:"research_context,omitempty"`
	Proof           *proofRequest      `json:"goal_review,omitempty"`
	State           *planningState     `json:"planning_state,omitempty"`
	Rejected        []taskplan.Step    `json:"rejected_steps,omitempty"`
	Round           int                `json:"plan_round,omitempty"`
	Feedback        string             `json:"feedback,omitempty"`
	Facts           []db.RunArtifact   `json:"verified_artifacts,omitempty"`
	Read            map[string]string  `json:"read_results,omitempty"`
	ProfileGuidance string             `json:"project_planning_guidance,omitempty"`
	Memory          []db.Memory        `json:"project_memory,omitempty"`
	Evidence        []db.ProjectEntity `json:"project_evidence,omitempty"`
	Hints           []string           `json:"owner_hints,omitempty"`
	PriorOutputs    []string           `json:"proposed_outputs,omitempty"`
}

type layerPlanner struct {
	engine       Engine
	claim        *db.RunPlanning
	skill        activeSkill
	profile      evolution.PlannerProfile
	modelSlots   chan struct{}
	previewRoles map[string]db.AgentRole
}

func (p layerPlanner) root(ctx context.Context, project int64, def taskplan.Definition, session db.AgentSession) ([]taskplan.Step, error) {
	role := session.Role
	if p.claim != nil && !role.Allows("execute_plan") {
		return nil, stalled("tool_denied: execute_plan")
	}
	if len(def.ContextEntities) > 0 && !role.Allows("read_evidence") {
		return nil, stalled("tool_denied: read_evidence")
	}
	if err := taskplan.ValidateDelegation(def); err != nil {
		return nil, err
	}
	if len(def.Sources) > 0 && (!def.IsReport() || p.claim == nil || (p.claim.Run.Mode != "auto" && p.claim.Run.Mode != "objective")) {
		return nil, errors.New("public source comparison requires an automatic run")
	}
	if p.claim != nil && (p.claim.Run.Mode == "auto" || p.claim.Run.Mode == "objective") && def.Skill == nil && def.Research == nil && len(def.Delegations) == 0 && len(def.Steps) == 0 {
		return p.autonomous(ctx, session, def)
	}
	child, err := p.collect(ctx, project, session, def, def.Delegations)
	if err != nil {
		return nil, err
	}
	steps := append(child, slices.Clone(def.Steps)...)
	if len(def.Steps) == 0 && len(child) > 0 && len(missingOutputs(def.Outputs, child)) == 0 {
		// Every leaf has checked its assigned operations against its own skill pin.
		return taskplan.Validate(def, steps)
	}
	delivery := def
	delivery.Outputs = missingOutputs(def.Outputs, child)
	worker, err := p.deliveryWorker(ctx, session, "@delivery", delivery)
	if err != nil {
		return nil, err
	}
	if err := p.prepareDelivery(ctx, project, worker, def.Skill, def.Steps); err != nil {
		return nil, err
	}
	if len(def.Steps) == 0 {
		var scope plannerScope
		scope, err = p.scope(ctx, project, def, steps)
		if err != nil {
			return nil, err
		}
		delivery.Delegations, delivery.ContextEntities = nil, nil
		steps, err = p.propose(ctx, project, worker, delivery, scope, func(extra []taskplan.Step) ([]taskplan.Step, error) {
			plan, err := validateSkillPlan(def, append(slices.Clone(steps), extra...), p.skill)
			if err != nil || len(def.Delegations) > 0 || p.profile.Workflow != "serial" {
				return plan, err
			}
			return p.profile.ApplyWorkflow(def, plan)
		})
	} else {
		steps, err = validateSkillPlan(def, steps, p.skill)
	}
	if err == nil && p.claim != nil && len(steps) > len(child) {
		err = p.engine.Store.SubmitAgentProposal(ctx, *p.claim, worker, steps[len(child):])
	}
	return steps, err
}

// Fixed plans and specialized workflows also run under a worker identity.
// Keep execution sessions under the root even at the subplanner depth limit.
func (p layerPlanner) deliveryWorker(ctx context.Context, parent db.AgentSession, key string, def taskplan.Definition) (db.AgentSession, error) {
	if !parent.Role.Allows("add_intent") {
		return db.AgentSession{}, stalled("tool_denied: add_intent")
	}
	if p.claim != nil {
		return p.engine.Store.StartWorker(ctx, *p.claim, p.claim.Session, taskplan.Subgoal{Key: key, Goal: def.Goal, Inputs: def.Inputs, Outputs: def.Outputs}, 1)
	}
	role := db.AgentRole{Kind: "worker", Key: "worker"}
	if p.previewRoles != nil {
		role = p.previewRoles["worker.1"]
		if role.Kind != "worker" {
			role = p.previewRoles["worker"]
		}
		if role.Kind != "worker" {
			return db.AgentSession{}, stalled("worker_role_unavailable")
		}
	}
	return db.AgentSession{Role: role, Path: "planner/" + key}, nil
}

func (p *layerPlanner) prepareDelivery(ctx context.Context, project int64, worker db.AgentSession, skill *taskplan.SkillRef, steps []taskplan.Step) error {
	if err := checkSteps(worker.Role, steps); err != nil {
		return err
	}
	if skill != nil {
		return p.loadPinned(ctx, project, worker, skill)
	}
	return nil
}

func (p layerPlanner) collect(ctx context.Context, project int64, parent db.AgentSession, root taskplan.Definition, children []taskplan.Subgoal) ([]taskplan.Step, error) {
	if len(children) > 0 && !parent.Role.Allows("add_intent") {
		return nil, stalled("tool_denied: add_intent")
	}
	type result struct {
		steps []taskplan.Step
		err   error
	}
	results := make([]result, len(children))
	var group sync.WaitGroup
	for i, goal := range children {
		group.Go(func() {
			results[i].steps, results[i].err = p.child(ctx, project, parent, root, goal)
		})
	}
	group.Wait()
	var proposals []taskplan.Step
	for _, result := range results {
		if result.err != nil {
			return nil, result.err
		}
		proposals = append(proposals, result.steps...)
	}
	return proposals, nil
}

func (p layerPlanner) child(ctx context.Context, project int64, parent db.AgentSession, root taskplan.Definition, goal taskplan.Subgoal) ([]taskplan.Step, error) {
	session := db.AgentSession{Path: parent.Path + "/" + goal.Key, Role: db.AgentRole{Kind: "subplanner"}}
	if p.previewRoles != nil {
		key := goal.Role
		if key == "" {
			key = "subplanner"
		}
		role, ok := p.previewRoles[key]
		if !ok || role.Kind != "subplanner" {
			return nil, stalled("delegated_role_unavailable")
		}
		session.Role = role
	}
	if p.claim != nil {
		child, err := p.engine.Store.StartSubplanner(ctx, *p.claim, parent, goal)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &PlanningWait{db.RunWait{Kind: "model", Reason: "delegated_role_unavailable"}}
		}
		if err != nil {
			return nil, err
		}
		session = child
	}
	nested, err := p.collect(ctx, project, session, root, goal.Children)
	if err != nil {
		return nil, err
	}
	steps := append(nested, slices.Clone(goal.Steps)...)
	def := taskplan.Definition{Goal: goal.Goal, Inputs: goal.Inputs, Outputs: missingOutputs(goal.Outputs, nested), Constraints: root.Constraints, Skill: root.Skill}
	var worker db.AgentSession
	if len(goal.Steps) > 0 || len(def.Outputs) > 0 {
		worker, err = p.deliveryWorker(ctx, session, fmt.Sprintf("@delivery-%d", session.ID), def)
		if err != nil {
			return nil, err
		}
		if err := p.prepareDelivery(ctx, project, worker, root.Skill, goal.Steps); err != nil {
			return nil, err
		}
	}
	if len(goal.Steps) == 0 && len(def.Outputs) > 0 {
		scope := plannerScope{PriorOutputs: stepOutputs(steps)}
		if p.claim != nil {
			scope.Hints, err = p.sessionHints(ctx, session)
			if err != nil {
				return nil, err
			}
		}
		steps, err = p.propose(ctx, project, worker, def, scope, func(extra []taskplan.Step) ([]taskplan.Step, error) {
			return taskplan.ValidateProposal(goal, append(slices.Clone(steps), extra...))
		})
	} else {
		steps, err = taskplan.ValidateProposal(goal, steps)
	}
	if err != nil {
		return nil, err
	}
	if root.Skill != nil {
		for _, step := range steps[len(nested):] {
			if !p.skill.allows(step) {
				return nil, errSkillUnavailable
			}
		}
	}
	if p.claim != nil {
		if len(steps) > len(nested) {
			if err := p.engine.Store.SubmitAgentProposal(ctx, *p.claim, worker, steps[len(nested):]); err != nil {
				return nil, err
			}
		}
		if err := p.engine.Store.SubmitAgentProposal(ctx, *p.claim, session, steps); err != nil {
			return nil, err
		}
	}
	return steps, nil
}

func stepOutputs(steps []taskplan.Step) []string {
	var outputs []string
	for _, step := range steps {
		outputs = append(outputs, step.Outputs...)
	}
	return outputs
}

func missingOutputs(outputs []string, steps []taskplan.Step) []string {
	existing := stepOutputs(steps)
	var missing []string
	for _, name := range outputs {
		if !slices.Contains(existing, name) {
			missing = append(missing, name)
		}
	}
	return missing
}

func (p layerPlanner) sessionHints(ctx context.Context, session db.AgentSession) ([]string, error) {
	role := session.Role
	if !role.Allows("read_session") {
		return nil, nil
	}
	return BoundTool(ctx, role, "read_session", func() ([]string, error) {
		return p.engine.Store.RunOwnerHints(ctx, p.claim.Run.ProjectID, p.claim.Run.ID, session)
	})
}

func (p layerPlanner) scope(ctx context.Context, project int64, def taskplan.Definition, steps []taskplan.Step) (plannerScope, error) {
	scope := plannerScope{PriorOutputs: stepOutputs(steps)}
	for _, raw := range def.ContextEntities {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return scope, err
		}
		role := db.AgentRole{Kind: "planner"}
		if p.claim != nil {
			role = p.claim.Session.Role
		}
		evidence, err := BoundTool(ctx, role, "read_evidence", func() (db.ProjectEntity, error) { return p.engine.Store.GetEntity(ctx, project, id) })
		if err != nil {
			return scope, err
		}
		if len(evidence.Evidence) > 12000 {
			return scope, errors.New("project evidence exceeds planning size limit")
		}
		scope.Evidence = append(scope.Evidence, evidence)
	}
	if p.claim != nil {
		planner := p.claim.Session
		planner.Path = "planner"
		hints, err := p.sessionHints(ctx, planner)
		if err != nil {
			return scope, err
		}
		scope.Hints = hints
	}
	return scope, nil
}

func (p layerPlanner) propose(ctx context.Context, project int64, session db.AgentSession, def taskplan.Definition, scope plannerScope,
	check func([]taskplan.Step) ([]taskplan.Step, error)) ([]taskplan.Step, error) {
	if session.Role.Kind != "worker" {
		return nil, stalled("delegate_required")
	}
	scope.State = &planningState{Role: "worker", Trigger: "delegation", Pending: def.Outputs}
	if p.claim != nil && p.engine.Memory != nil && session.Role.Allows("recall_memory") {
		items, err := BoundTool(ctx, session.Role, "recall_memory", func() ([]db.Memory, error) { return p.engine.Memory.Recall(ctx, p.claim.Run, p.claim.Definition.Goal) })
		if err != nil {
			return nil, err
		}
		scope.Memory = items
	}
	scope.ProfileGuidance = p.profile.Guidance
	// Pinned browser tasks use the interactive loop only during a real run.
	// The original proposal checker still enforces the reviewed file contract.
	if p.claim != nil && p.skill.builtin &&
		(p.claim.Run.Mode == "auto" || p.claim.Run.Mode == "objective") &&
		p.engine.browserEnabled(ctx, project, session.Role) {
		d, err := p.turn(ctx, session, def, &scope, true)
		if err != nil {
			return nil, err
		}
		if d.More || len(d.Steps) == 0 {
			return nil, stalled("invalid_tool")
		}
		return check(d.Steps)
	}
	skill, err := p.planningSkill(ctx, project, session.Role, def)
	if err != nil {
		return nil, err
	}
	payload, redact, err := p.engine.planningPayload(ctx, project, def, skill, scope)
	if err != nil {
		return nil, err
	}
	request := makePlannerRequest(payload)
	request.System[0] = rolePrompt("worker") + "\n" + evidenceRole + "\n" + request.System[0]
	role := session.Role
	request.Tools = scopedTools(role, decisionTools(true, false)[:1])
	if len(request.Tools) == 0 {
		return nil, stalled("no_visible_tools")
	}
	request.System[0] = strings.ReplaceAll(request.System[0], "No tools, paths, commands or side effects.", "Use only the supplied tools or a JSON array. No paths, commands or side effects.")
	scopePrompt(&request, role)
	parse := func(raw string, clean func(string) string) ([]taskplan.Step, error) {
		if clean != nil {
			raw = clean(raw)
		}
		d, err := decodeDecision(raw)
		if err != nil || len(d.Steps) == 0 || d.More || !allowedDecision(d, request.Tools) {
			return nil, stalled("invalid_tool")
		}
		return check(d.Steps)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case p.modelSlots <- struct{}{}:
	}
	defer func() { <-p.modelSlots }()
	if p.claim == nil {
		provider, _, ok := p.engine.DefaultPlannerProvider(ctx)
		if !ok || provider == nil {
			return nil, errors.New("supply an explicit file plan or configure an Aegiss planner")
		}
		set := commandTools(role, request.Tools)
		request.Tools = set.Schemas()
		reply, err := completePlanning(ctx, provider, request, p.engine.ModelCallTimeout())
		if err != nil && toolsUnsupported(err) {
			reply, err = completePlanning(ctx, provider, textProtocol(request), p.engine.ModelCallTimeout())
		}
		if err != nil {
			return nil, err
		}
		return parse(set.reply(ctx, reply), redact)
	}
	models := p.taskModels(ctx, session.Role)
	if len(models) == 0 {
		if p.engine.Planner == nil && len(p.engine.PlanningModels) == 0 && session.Role.Model == "" {
			return nil, errors.New("supply an explicit file plan or configure an Aegiss planner")
		}
		return nil, &PlanningWait{db.RunWait{Kind: "model", Reason: "required_model_unavailable"}}
	}
	failure := "planning_alternatives_exhausted"
	for modelIndex, model := range models {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		reply, err := p.recordedCall(ctx, session, model, request, payload, redact, modelIndex == len(models)-1)
		switch {
		case errors.Is(err, errModelUnavailable):
			failure = modelFailureReason(err)
			continue
		case err != nil:
			return nil, err
		}
		if err := p.recordGuidance(ctx, session, skill, payload); err != nil {
			return nil, err
		}
		if validated, err := parse(reply, nil); err == nil {
			return validated, nil
		}
		failure = "planning_alternatives_exhausted"
	}
	return nil, stalled(failure)
}

func textProtocol(req llm.CompletionRequest) llm.CompletionRequest {
	schemas, _ := json.Marshal(req.Tools)
	instruction := "本次只使用文本协议，返回一个工具的参数 JSON 对象，不得调用工具。"
	if hasTool(req.Tools, "submit_steps") {
		instruction += "文件操作用 steps 数组，并在每步用 operation 标明工具名。"
	}
	req.System = append(slices.Clone(req.System), instruction+"仅允许以下工具及参数。"+string(schemas))
	req.Tools = nil
	return req
}

func (p layerPlanner) recordedCall(ctx context.Context, session db.AgentSession, model PlanningModel, request llm.CompletionRequest,
	payload []byte, redact func(string) string, lastModel bool) (string, error) {
	set := commandTools(session.Role, request.Tools)
	request.Tools = set.Schemas()
	reply, err := p.callWithRetries(ctx, session, set, model, request, payload, redact, lastModel)
	if len(request.Tools) > 0 && errors.Is(err, errToolsUnsupported) {
		return p.callWithRetries(ctx, session, set, model, textProtocol(request), payload, redact, lastModel)
	}
	return reply, err
}

func (p layerPlanner) callWithRetries(ctx context.Context, session db.AgentSession, set *ToolSet, model PlanningModel, request llm.CompletionRequest,
	payload []byte, redact func(string) string, lastModel bool) (string, error) {
	binding, _ := json.Marshal([]any{session.Role.Version, request.Tools, request.System})
	key := fmt.Sprintf("%s:%s:%x", session.Path, model.Name, sha256.Sum256(append(binding, payload...)))
	if p.claim.RetrySeq > 0 {
		key = fmt.Sprintf("retry%d:%s", p.claim.RetrySeq, key)
	}
	// Try configured fallbacks first. Only repeat an unanswered model call,
	// never the tools, browser commands or file operations that led to it.
	reply, err := p.recordedAttempt(ctx, session, set, model, request, redact, key)
	if !lastModel || !retryableCall(err) {
		return reply, err
	}
	for i := 0; retryableCall(err); i++ {
		timeout := errors.Is(err, errModelTimeout)
		if !WaitModelRetry(ctx, i) {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			break
		}
		// Keep existing timeout keys so a recovered claim uses its ledger.
		kind := "transient"
		if timeout {
			kind = "timeout"
		}
		retryKey := fmt.Sprintf("%s:%s-retry:%d", key, kind, i+1)
		reply, err = p.recordedAttempt(ctx, session, set, model, request, redact, retryKey)
	}
	return reply, err
}

func (p layerPlanner) recordedAttempt(ctx context.Context, session db.AgentSession, set *ToolSet, model PlanningModel, request llm.CompletionRequest,
	redact func(string) string, key string) (string, error) {
	run := p.claim.Run
	if run.State == "evaluating" {
		if err := p.engine.Store.ExtendReview(ctx, run); err != nil {
			return "", err
		}
	}
	timeout := p.engine.ModelCallTimeout()
	call, claimed, err := p.engine.Store.BeginModelCall(ctx, *p.claim, session, key, model.Name, model.Price, timeout)
	if err != nil {
		return "", err
	}
	if !claimed {
		if call.Reason == "model_transient" {
			return "", errModelTransient
		}
		if call.Reason == "model_timeout" {
			return "", errModelTimeout
		}
		if call.Reason == "tools_unsupported" {
			return "", errToolsUnsupported
		}
		if call.Reply != nil {
			return *call.Reply, nil
		}
		return "", errModelUnavailable
	}
	callCtx := callContextWithoutTotalCap(ctx, timeout, model.Stream)
	defer callCtx.cancel()
	var capt *llmrec.Capture
	sessionID := fmt.Sprintf("proj%d-run%d-%s", run.ProjectID, run.ID, session.Path)
	callCtx.ctx = llmrec.WithAttribution(callCtx.ctx, llmrec.Attribution{
		ProjectID: run.ProjectID,
		RunID:     run.ID,
		Worker:    session.Role.Key,
	})
	if !llmrec.IsWrapped(model.Provider) {
		if p.engine.Store != nil && p.engine.Store.LLMRecordingEnabled(ctx) {
			callCtx.ctx, capt = withCallCapture(callCtx.ctx, sessionID)
		} else {
			callCtx.ctx, _ = withCallCapture(callCtx.ctx, sessionID)
		}
	} else {
		callCtx.ctx = transcript.WithSessionID(callCtx.ctx, sessionID)
	}
	reqToSend := request
	if model.MaxTokens > 0 && (reqToSend.MaxTokens == 0 || model.MaxTokens < reqToSend.MaxTokens) {
		reqToSend.MaxTokens = model.MaxTokens
	}
	started := time.Now()
	message, _, usage, callErr := invokeModelCall(callCtx.ctx, model.Provider, reqToSend, model.Stream)
	latencyMs := int(time.Since(started).Milliseconds())
	var reply *string
	var actual *int64
	reason := ""
	if callErr == nil {
		if p.engine.LLMHealth != nil && model.ProfileID > 0 {
			p.engine.LLMHealth.Pass(model.ProfileID)
		}
		clean := set.reply(ctx, message)
		if len(clean) > 128<<10 {
			clean = ""
		}
		if redact != nil {
			clean = redact(clean)
		}
		reply = &clean
		if model.Price.Priced && (usage.InputTokens >= 0 && usage.OutputTokens >= 0 &&
			usage.InputTokens+usage.OutputTokens > 0 && usage.InputTokens <= 100_000_000 && usage.OutputTokens <= 100_000_000) {
			value := int64(usage.InputTokens)*model.Price.Input + int64(usage.OutputTokens)*model.Price.Output
			actual = &value
		}
	} else {
		if p.engine.LLMHealth != nil && model.ProfileID > 0 && !errors.Is(callErr, context.Canceled) {
			hard := modelprovider.IsQuotaExhaustedMessage(callErr.Error()) || strings.Contains(callErr.Error(), "status 401:") || strings.Contains(callErr.Error(), "status 403:") || strings.Contains(callErr.Error(), "status 402:")
			p.engine.LLMHealth.Trip(model.ProfileID, callErr.Error(), hard)
		}
		if len(request.Tools) > 0 && toolsUnsupported(callErr) {
			reason = "tools_unsupported"
		} else if errors.Is(callCtx.ctx.Err(), context.DeadlineExceeded) || errors.Is(callErr, context.DeadlineExceeded) {
			reason = "model_timeout"
		} else if ctx.Err() == nil && TransientModelError(callErr) {
			reason = "model_transient"
		} else {
			reason = "model_call_failed"
		}
	}
	modelLabel := model.ModelID
	if modelLabel == "" {
		modelLabel = model.Name
	}
	profName := model.ProfileName
	if profName == "" {
		profName = model.Name
	}
	reqBytes, _ := json.Marshal(reqToSend)
	respText := ""
	if reply != nil {
		respText = *reply
	}
	if !llmrec.IsWrapped(model.Provider) {
		p.engine.RecordLLMWire(ctx, run.ProjectID, run.ID, sessionID, session.Role.Key, profName, modelLabel, latencyMs, usage, string(reqBytes), respText, capt, callErr)
	}
	raw, _ := json.Marshal(usage)
	settle, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	if err := p.engine.Store.FinishModelCall(settle, run.ProjectID, call.ID, actual, raw, reply, reason); err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if reason == "model_transient" {
		return "", errModelTransient
	}
	if reason == "model_timeout" {
		return "", errModelTimeout
	}
	if reason == "tools_unsupported" {
		return "", errToolsUnsupported
	}
	if reply == nil {
		return "", errModelUnavailable
	}
	return *reply, nil
}

type callTimeoutHandle struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func callContextWithoutTotalCap(ctx context.Context, timeout time.Duration, stream bool) callTimeoutHandle {
	if stream || timeout <= 0 {
		c, cancel := context.WithCancel(ctx)
		return callTimeoutHandle{ctx: c, cancel: cancel}
	}
	c, cancel := context.WithTimeout(ctx, timeout)
	return callTimeoutHandle{ctx: c, cancel: cancel}
}

func invokeModelCall(ctx context.Context, provider llm.Provider, req llm.CompletionRequest, stream bool) (llm.Message, string, llm.Usage, error) {
	if !stream {
		return provider.Complete(ctx, req)
	}
	var msg llm.Message
	msg.Role = llm.RoleAssistant
	var stopReason string
	var usage llm.Usage
	var textBuf, thinkBuf, toolJSON strings.Builder
	var activeThinkSig, activeToolID, activeToolName string
	flushThinking := func() {
		if thinkBuf.Len() == 0 && activeThinkSig == "" {
			return
		}
		msg.Content = append(msg.Content, llm.ContentBlock{Type: llm.BlockThinking, Thinking: thinkBuf.String(), Signature: activeThinkSig})
		thinkBuf.Reset()
		activeThinkSig = ""
	}
	flushText := func() {
		if textBuf.Len() == 0 {
			return
		}
		msg.Content = append(msg.Content, llm.TextBlock(textBuf.String()))
		textBuf.Reset()
	}
	flushTool := func() {
		if activeToolID == "" && activeToolName == "" {
			return
		}
		raw := strings.TrimSpace(toolJSON.String())
		if raw == "" {
			raw = "{}"
		}
		msg.Content = append(msg.Content, llm.ContentBlock{
			Type:  llm.BlockToolUse,
			ID:    activeToolID,
			Name:  activeToolName,
			Input: json.RawMessage(raw),
		})
		activeToolID, activeToolName = "", ""
		toolJSON.Reset()
	}
	for ev, err := range provider.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", usage, err
		}
		switch ev.Type {
		case llm.SETextDelta:
			flushThinking()
			flushTool()
			textBuf.WriteString(ev.Text)
		case llm.SEThinkingDelta:
			flushText()
			flushTool()
			thinkBuf.WriteString(ev.Text)
		case llm.SEThinkingSignature:
			activeThinkSig = ev.Text
		case llm.SEToolUseStart:
			flushThinking()
			flushText()
			flushTool()
			activeToolID = ev.ToolID
			activeToolName = ev.ToolName
		case llm.SEToolInputJSON:
			toolJSON.WriteString(ev.Text)
		case llm.SEMessageStart, llm.SEMessageDelta:
			if ev.StopReason != "" {
				stopReason = ev.StopReason
			}
			if ev.Usage.InputTokens > 0 {
				usage.InputTokens = ev.Usage.InputTokens
			}
			if ev.Usage.OutputTokens > 0 {
				usage.OutputTokens = ev.Usage.OutputTokens
			}
			if ev.Usage.CacheReadTokens > 0 {
				usage.CacheReadTokens = ev.Usage.CacheReadTokens
			}
			if ev.Usage.CacheWriteTokens > 0 {
				usage.CacheWriteTokens = ev.Usage.CacheWriteTokens
			}
		case llm.SEMessageStop:
			flushThinking()
			flushText()
			flushTool()
		}
	}
	flushThinking()
	flushText()
	flushTool()
	return msg, stopReason, usage, nil
}

var errModelUnavailable = errors.New("planner call failed")
var errModelTimeout = fmt.Errorf("%w: timeout", errModelUnavailable)

var errModelTransient = fmt.Errorf("%w: transient", errModelUnavailable)

func retryableCall(err error) bool {
	return errors.Is(err, errModelTimeout) || errors.Is(err, errModelTransient)
}

func modelFailureReason(err error) string {
	if errors.Is(err, errModelTransient) {
		return "model_transient"
	}
	if errors.Is(err, errModelTimeout) {
		return "model_timeout"
	}
	return "model_call_failed"
}

var errToolsUnsupported = errors.New("provider rejected tool schemas")

// Only explicit request-shape rejection qualifies for the text transport.
// Never switch transports on timeouts, rate limits or ambiguous failures.
func toolsUnsupported(err error) bool {
	msg := strings.ToLower(err.Error())
	return (strings.Contains(msg, "status 400:") || strings.Contains(msg, "status 422:")) &&
		(strings.Contains(msg, "tool") || strings.Contains(msg, "function calling")) &&
		(strings.Contains(msg, "not support") || strings.Contains(msg, "unsupported") || strings.Contains(msg, "unknown parameter") || strings.Contains(msg, "not allowed"))
}

func (e Engine) ModelCallTimeout() time.Duration {
	return llmhttp.DefaultCallTimeout
}

func (e Engine) allPlanningModels() []PlanningModel {
	models := slices.Clone(e.PlanningModels)
	if len(models) == 0 && e.Planner != nil {
		name := e.Model
		if name == "" {
			name = "default"
		}
		models = []PlanningModel{{Provider: e.Planner, Name: name}}
	}
	return models
}
