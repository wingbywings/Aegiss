package execution

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/capability"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/taskplan"
	"github.com/wingbywings/Aegiss/internal/websearch"
	"github.com/wingbywings/Aegiss/llmpool"
)

type Engine struct {
	MCPVault           *credential.Vault `json:"-"`
	Browser            *BrowserSource
	BrowserSite        *resource.BrowserSite
	Store              *db.AegissStore
	DataDir            string
	Planner            llm.Provider
	Model              string
	PlanningModels     []PlanningModel
	InstanceProfiles   []db.LLMProfile `json:"-"`
	LLMHealth          *llmpool.Registry
	LLMLimiters        *LimiterCache
	Sandbox            *sandbox.Manager
	PlanningDeployment string
	ProjectRedactor    func(context.Context, int64) (func(string) string, error)
	Memory             *MemoryService
	WebSearch          *websearch.Client
	GlobalProxy        egressproxy.Config
}

func (e Engine) Run(ctx context.Context) {
	RunLive(ctx, func() (Engine, func()) { return e, func() {} })
}

// RunLive pins one configuration for each unit of work. Changing configuration
// neither interrupts active claims nor starts a second set of dispatchers.
func RunLive(ctx context.Context, acquire func() (Engine, func())) {
	var group sync.WaitGroup
	dispatch := func(work func(Engine, context.Context) error) {
		group.Go(func() {
			poll(ctx, func(ctx context.Context) error {
				engine, release := acquire()
				defer release()
				return work(engine, ctx)
			})
		})
	}
	// Indexing has its own bounded loop so a slow embedding service cannot
	// delay expiry, other maintenance or session assembly.
	group.Go(func() {
		var current *MemoryService
		var cursors map[int64]int64
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				engine, release := acquire()
				if m := engine.Memory; m != nil && m.KnowledgeSource != nil {
					if current != m {
						current = m
						cursors = make(map[int64]int64)
					}
					src := m.KnowledgeSource
					projects, err := engine.Store.PendingKnowledgeProjects(ctx, src.ProjectID, src.Binding, src.Dimensions)
					if err != nil && ctx.Err() == nil {
						log.Print("[memory] cannot list pending domain indexes")
					}
					for _, p := range projects {
						if ctx.Err() != nil {
							break
						}
						idx := engine.KnowledgeIndex(p)
						if idx == nil || idx.BackingOff() {
							continue
						}
						cursors[p], err = engine.Store.IndexKnowledge(ctx, idx, cursors[p])
						if err != nil && ctx.Err() == nil {
							log.Printf("[memory] semantic indexing deferred for domain %d", p)
						}
					}
				}
				release()
			}
		}
	})
	dispatch(Engine.planNext)
	for range 2 {
		dispatch(Engine.verifyNext)
	}
	dispatch(func(e Engine, ctx context.Context) error {
		return e.Store.AdvanceObjective(ctx, time.Now(), 0)
	})
	for range 2 {
		dispatch(Engine.workNext)
	}
	group.Go(func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				e, release := acquire()
				if err := e.Store.PauseExpired(ctx, 0); err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, db.ErrAegissStale) {
					log.Printf("run expiry: %v", err)
				}
				if e.Memory != nil {
					e.Memory.maintainOnce(ctx)
				}
				release()
			}
		}
	})
	group.Wait()
}

func poll(ctx context.Context, work func(context.Context) error) {
	for ctx.Err() == nil {
		err := work(ctx)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, db.ErrAegissStale) && ctx.Err() == nil {
			log.Printf("Aegiss dispatch: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (e Engine) planNext(ctx context.Context) error {
	claim, err := e.Store.ClaimRunPlanning(ctx)
	if err != nil {
		return err
	}
	if claim.Definition.PlannerRole != "" && claim.Definition.PlannerRole != claim.Session.Role.Key {
		return e.Store.ParkPlanning(ctx, claim, db.RunWait{Kind: "model", Reason: "planner_role_unavailable"})
	}

	work, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func(lease db.RunPlanning) {
		defer close(done)
		ticker := time.NewTicker(12 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-ticker.C:
				if err := e.Store.RenewPlanningClaim(work, lease); err != nil {
					cancel()
					return
				}
			}
		}
	}(claim)
	planner := layerPlanner{engine: e, claim: &claim, modelSlots: make(chan struct{}, 2)}
	if claim.Profile.ID != nil && claim.Profile.Binding == e.PlannerProfileBinding() {
		planner.profile = claim.Profile.Definition
	}
	steps, err := planner.root(work, claim.Run.ProjectID, claim.Definition, claim.Session)
	workErr := work.Err()
	cancel()
	<-done
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if workErr != nil {
		return db.ErrAegissStale
	}
	var waiting *PlanningWait
	if errors.As(err, &waiting) {
		return e.Store.ParkPlanning(ctx, claim, waiting.Wait)
	}
	if err != nil {
		return e.Store.FinishRunPlanning(ctx, claim, nil, err.Error())
	}
	return e.Store.FinishRunPlanning(ctx, claim, steps, "")
}

var fileOperations = capability.FileInstructions()

var plannerInstructions = "Produce a JSON array of file-operation steps for the goal. If it cannot be achieved with the allowed operations, return [].\n" + fileInstructions

var fileInstructions = `Each object has key, operation, inputs, outputs and optional after, text, column. Names are single safe filenames. A reference is input:<provided id> or artifact:<output filename>. An after entry is a step key.
Do not invent file content or claim to have inspected inputs. Use exactly the required output names. No tools, paths, commands or side effects. Return JSON only.
Allowed operations:` + fileOperations

func (e Engine) Plan(ctx context.Context, definition taskplan.Definition) ([]taskplan.Step, error) {
	return e.PlanProject(ctx, 0, definition)
}

func (e Engine) PlanProject(ctx context.Context, project int64, definition taskplan.Definition) ([]taskplan.Step, error) {
	planner := layerPlanner{engine: e, modelSlots: make(chan struct{}, 2)}
	role := db.AgentRole{Kind: "planner"}
	if project > 0 && e.Store != nil {
		roles, err := e.Store.ListAgentRoles(ctx, project)
		if err != nil {
			return nil, err
		}
		planner.previewRoles = map[string]db.AgentRole{}
		for _, r := range roles {
			planner.previewRoles[r.Key] = r
		}
		key := definition.PlannerRole
		if key == "" {
			key = "planner"
		}
		role = planner.previewRoles[key]
		if role.Kind != "planner" {
			return nil, stalled("planner_role_unavailable")
		}
	}
	return planner.root(ctx, project, definition, db.AgentSession{Path: "planner", Role: role})
}

func (e Engine) planningPayload(ctx context.Context, project int64, definition taskplan.Definition, skill activeSkill, scope plannerScope) ([]byte, func(string) string, error) {
	// Task labels, private remarks and related IDs are local UI metadata.
	definition.Options = nil
	raw, err := json.Marshal(struct {
		taskplan.Definition
		plannerScope
		SkillGuidance string `json:"skill_guidance,omitempty"`
	}{definition, scope, skill.guidance})
	if err != nil {
		return nil, nil, err
	}
	if len(raw) > 96<<10 {
		if definition.Skill == nil && skill.guidance != "" {
			return e.planningPayload(ctx, project, definition, activeSkill{}, scope)
		}
		return nil, nil, errors.New("planning context exceeds size limit")
	}
	var redact func(string) string
	if e.ProjectRedactor != nil && project > 0 {
		redact, err = e.ProjectRedactor(ctx, project)
		if err != nil {
			return nil, nil, errors.New("planner input could not be sanitized")
		}
		raw, err = credential.RedactJSONStrings(raw, redact)
		if err != nil {
			return nil, nil, errors.New("planner input could not be sanitized")
		}
	}
	return raw, redact, nil
}

func completePlanning(ctx context.Context, provider llm.Provider, request llm.CompletionRequest, timeout time.Duration) (llm.Message, error) {
	call, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	message, _, _, err := provider.Complete(call, request)
	if err != nil {
		return llm.Message{}, errModelUnavailable
	}
	return message, nil
}

func decodePlanningSteps(payload string, redact func(string) string) ([]taskplan.Step, error) {
	payload, err := plannerJSON(payload)
	if err != nil {
		return nil, err
	}
	if redact != nil {
		clean, err := credential.RedactJSONStrings([]byte(payload), redact)
		if err != nil {
			return nil, errors.New("planner did not return a valid file plan")
		}
		payload = string(clean)
	}
	var steps []taskplan.Step
	decoder := json.NewDecoder(strings.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&steps); err != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return nil, errors.New("planner did not return a valid file plan")
	}
	return steps, nil
}

func (e Engine) verifyNext(ctx context.Context) error {
	run, err := e.Store.ClaimRunEvaluation(ctx)
	if err != nil {
		return err
	}
	def, err := e.Store.RunDefinition(ctx, run)
	if err != nil {
		return err
	}
	claim, err := e.Store.StartGoalReview(ctx, run, def)
	if err != nil {
		return err
	}
	planner := layerPlanner{engine: e, claim: &claim}
	if claim.Profile.ID != nil && claim.Profile.Binding == e.PlannerProfileBinding() {
		planner.profile = claim.Profile.Definition
	}
	return planner.reviewRun(ctx)
}

func (e Engine) workNext(ctx context.Context) error {
	claim, err := e.Store.ClaimRunStep(ctx)
	if err != nil {
		return err
	}
	work, cancel := context.WithTimeout(ctx, 25*time.Second)
	observed := make(chan struct{})
	go func() {
		defer close(observed)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-ticker.C:
				valid, err := e.Store.VerifyRunAttempt(work, claim)
				if err != nil || !valid {
					cancel()
					return
				}
			}
		}
	}()
	planner := layerPlanner{engine: e}
	artifacts, reason := planner.execute(work, claim)
	workErr := work.Err()
	cancel()
	<-observed
	if ctx.Err() != nil || errors.Is(workErr, context.Canceled) {
		settle, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		return e.Store.InterruptRunAttempt(settle, claim)
	}
	if errors.Is(workErr, context.DeadlineExceeded) {
		reason = "file operation timed out"
	}
	return e.Store.FinishRunStep(ctx, claim, artifacts, reason)
}

func (p layerPlanner) execute(ctx context.Context, claim db.StepAttempt) ([]db.RunArtifact, string) {
	if claim.Planner.Kind != "planner" || !claim.Planner.Allows("execute_plan") {
		return nil, "planner tool denied"
	}
	if claim.Executor.Kind != "worker" || checkSteps(claim.Executor, []taskplan.Step{claim.Step}) != nil {
		return nil, "executor tool denied"
	}
	// The runner receives the validated, claimed operation. Model arguments
	// cannot replace its project, step, file references or attempt identity.
	type result struct {
		artifacts []db.RunArtifact
		reason    string
	}
	out, err := invokeBound(ctx, claim.Executor, claim.Step.Operation, false, func() (result, error) {
		var r result
		r.artifacts, r.reason = p.runFile(ctx, claim)
		return r, nil
	})
	if err != nil {
		return nil, "worker tool unavailable"
	}
	return out.artifacts, out.reason
}

func (p layerPlanner) runFile(ctx context.Context, claim db.StepAttempt) ([]db.RunArtifact, string) {
	e := p.engine
	if claim.Step.Skill != nil {
		skill, err := e.resolveSkill(ctx, claim.Run.ProjectID, claim.Executor.SkillAgentKey(), claim.Step.Skill)
		if err != nil || !skill.allows(claim.Step) {
			return nil, errSkillUnavailable.Error()
		}
		if claim.RestoredSkill {
			if err := e.Store.RecordRestoredSkill(ctx, claim, skill.id); err != nil {
				return nil, errSkillUnavailable.Error()
			}
		}
	}
	refs, err := e.Store.RunStepInputs(ctx, claim)
	if err != nil {
		return nil, "step input references could not be resolved"
	}
	inputs, err := readInputs(e.DataDir, claim, refs)
	if err != nil {
		return nil, "step inputs failed size or digest verification"
	}
	outputs, err := taskplan.Execute(ctx, claim.Step, inputs)
	if err != nil {
		return nil, "file operation failed"
	}
	artifacts, err := saveOutputs(e.DataDir, claim, outputs)
	if err != nil {
		return nil, "result could not be committed with a verified receipt"
	}
	return artifacts, ""
}
