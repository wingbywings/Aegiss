package runtimeapi

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/guard"
	"github.com/wingbywings/Aegiss/internal/intercept"
	"github.com/wingbywings/Aegiss/internal/modelprovider"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/settings"
	"github.com/wingbywings/Aegiss/llmrec"
	"github.com/wingbywings/Aegiss/sidequestion"
)

const (
	plannerDebounce        = 800 * time.Millisecond
	plannerHeartbeat       = execution.PlannerHeartbeat
	finalRoundGrace        = 90 * time.Second
	defaultThinkingRetries = modelprovider.EmptyRetries
)

func envIntOr(key string, def int) int {
	if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return def
}

func envDurationSecOr(key string, def time.Duration) time.Duration {
	n, err := strconv.ParseInt(strings.TrimSpace(os.Getenv(key)), 10, 64)
	if err != nil || n < 0 || n > math.MaxInt64/int64(time.Second) {
		return def
	}
	return time.Duration(n) * time.Second
}

// Zero disables the per-run limit. The task deadline still applies to both roles.
func plannerRunLimits() (int, time.Duration) {
	return envIntOr("AEGISS_PLANNER_MAX_TURNS", 0), envDurationSecOr("AEGISS_PLANNER_MAX_DURATION_S", 0)
}

func workerRunLimits() (int, time.Duration) {
	return envIntOr("AEGISS_WORKER_MAX_TURNS", 0), envDurationSecOr("AEGISS_WORKER_MAX_DURATION_S", 20*time.Minute)
}

func noaEnabled() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("AEGISS_NOA_ENABLED")))
	return v == "1" || v == "true"
}

type resolvedLLM struct {
	Primary      *execution.PlanningModel
	Provider     llm.Provider
	Model        string
	WindowTokens int
	Streaming    bool
	MaxTokens    int
}

type liveTurn struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
}

type expRuntime struct {
	periodLimit      chan struct{}
	ctx              context.Context
	cancel           context.CancelFunc
	done             chan struct{}
	wg               sync.WaitGroup
	wakeCh           chan agentrt.TriggerEvent
	slotsMu          sync.RWMutex
	workerLimit      int
	workWakeCh       chan struct{}
	paused           bool
	draining         atomic.Bool
	finalRound       atomic.Bool
	holdAutoComplete atomic.Bool
	turbo            atomic.Bool
	finalDone        chan struct{}
	finalOnce        sync.Once

	execMu       sync.Mutex
	plannerPhase string
	execCancel   context.CancelCauseFunc
	execCtx      context.Context

	workMu       sync.Mutex
	works        map[int64]context.CancelCauseFunc
	workAttempts map[int64]int64

	steerMu  sync.Mutex
	steerBox map[int64][]string

	timeoutStreakMu    sync.Mutex
	timeoutStreak      int
	timeoutStreakFacts int
}

const defaultWorkerTimeoutStreakLimit = 3

func workerTimeoutStreakLimit() int {
	raw := strings.TrimSpace(os.Getenv("AEGISS_WORKER_TIMEOUT_STREAK_LIMIT"))
	if raw == "" {
		return defaultWorkerTimeoutStreakLimit
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return defaultWorkerTimeoutStreakLimit
	}
	if v > 20 {
		return 20
	}
	return v
}

func (le *LiveEngine) recordWorkerOutcomeForStreak(rt *expRuntime, expID int64, state, cause string) (tripped bool, limit int) {
	if rt == nil {
		return false, 0
	}
	if state == db.StateIntentDone {
		rt.timeoutStreakMu.Lock()
		rt.timeoutStreak = 0
		rt.timeoutStreakMu.Unlock()
		return false, 0
	}
	if cause != "worker_timeout" {
		return false, 0
	}
	limit = workerTimeoutStreakLimit()
	if limit <= 0 {
		return false, 0
	}
	facts := 0
	if le != nil && le.store != nil {
		if nodes, err := le.store.ExplorationGraph(expID).ListNodes(context.Background()); err == nil {
			for _, n := range nodes {
				if n.Kind == db.NodeKindFact && n.State == db.StateFactConfirmed {
					facts++
				}
			}
		}
	}
	rt.timeoutStreakMu.Lock()
	defer rt.timeoutStreakMu.Unlock()
	if rt.timeoutStreak == 0 || facts > rt.timeoutStreakFacts {
		rt.timeoutStreak = 1
		rt.timeoutStreakFacts = facts
	} else {
		rt.timeoutStreak++
	}
	if rt.timeoutStreak >= limit {
		rt.timeoutStreak = 0
		return true, limit
	}
	return false, limit
}

// LiveEngine drives event-driven exploration loops (debounced Planner + concurrent
// Worker pool) for active explorations, emitting live updates via Broadcaster.
type LiveEngine struct {
	extensionWake chan struct{}
	scheduleWake  chan struct{}
	lifecycle     sync.RWMutex
	discovery     discoveryQueue
	store         *db.AegissStore
	engine        atomic.Pointer[execution.Engine]
	bc            *Broadcaster
	transcripts   *transcript.Store
	coordinator   *intercept.Coordinator
	jevMu         sync.Mutex
	jevFile       settings.File
	compactor     *agentrt.Compactor

	auditMu      sync.Mutex
	auditProject int64
	cancelAudit  context.CancelFunc

	mu       sync.Mutex
	runtimes map[int64]*expRuntime

	sideMu   sync.Mutex
	sideRuns map[*liveTurn]sidequestion.Parent

	convMu   sync.Mutex
	convRuns map[int64]*liveTurn
	convWG   sync.WaitGroup

	mainMu   sync.Mutex
	mainRuns map[int64]*liveTurn
	mainWG   sync.WaitGroup
}

func NewLiveEngine(store *db.AegissStore, engine execution.Engine, bc *Broadcaster) *LiveEngine {
	txDir := ""
	if engine.DataDir != "" {
		txDir = engine.DataDir + "/transcripts"
	}
	var tx *transcript.Store
	if txDir != "" {
		tx = transcript.NewStore(txDir)
	}
	if bc == nil {
		bc = NewBroadcaster()
	}
	le := &LiveEngine{
		extensionWake: make(chan struct{}, 1),
		scheduleWake:  make(chan struct{}, 1),
		discovery:     discoveryQueue{wake: make(chan struct{}, 1), states: make(map[int64]discoveryState)},
		store:         store,
		bc:            bc,
		transcripts:   tx,
		compactor:     agentrt.NewCompactor(nil, ""),
		runtimes:      map[int64]*expRuntime{},
		sideRuns:      map[*liveTurn]sidequestion.Parent{},
		convRuns:      map[int64]*liveTurn{},
		mainRuns:      map[int64]*liveTurn{},
	}
	if store != nil {
		store.SetPauseNotifier(func(id int64) {
			bc.Publish(expStreamKey(id), db.Activity{ExplorationID: id, Kind: "pause_report_changed"})
		})
	}
	le.ApplyEngine(engine)
	var seedErr error
	if store != nil {
		sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if engine.DataDir != "" {
			if status, err := store.SchemaStatus(sctx); err == nil {
				le.jevFile = settings.File{Dir: engine.DataDir, Instance: status.InstanceID}
			}
		}
		seedErr = intercept.EnsureBuiltinApprovalRules(sctx, store)
		if seedErr != nil {
			log.Printf("approval initialization failed, blocking tools: %v", seedErr)
		}
		cancel()
	}
	le.coordinator = intercept.NewCoordinator(store, 10*time.Minute, func(ev string, req *db.ApprovalRequest) {
		var expID, convID int64
		if req != nil && req.ExplorationID != nil {
			expID = *req.ExplorationID
		}
		if req != nil && req.ConversationID != nil {
			convID = *req.ConversationID
		}
		bc.PublishGlobal(GlobalEvent{Type: ev, ExplorationID: expID, ConversationID: convID, Status: req.Status, Summary: req.Tool + ": " + req.Reason})
		if expID > 0 {
			bc.PublishStatus(expStreamKey(expID), StreamStatus{Status: ev, Summary: req.Tool + ": " + req.Reason})
		}
		if convID > 0 {
			bc.PublishStatus(convStreamKey(convID), StreamStatus{Status: ev, Summary: req.Tool + ": " + req.Reason, Running: true})
		}
	})
	le.coordinator.InitErr = seedErr
	le.coordinator.ReviewerFor = le.reviewerFor
	le.coordinator.Redact = func(ctx context.Context, id int64) (func(string) string, error) {
		if r := le.engine.Load().ProjectRedactor; r != nil {
			return r(ctx, id)
		}
		return func(s string) string { return s }, nil
	}
	return le
}

// ApplyEngine publishes an immutable configuration for subsequent rounds.
// Existing calls retain their provider and keep their event subscriptions.
func (le *LiveEngine) ApplyEngine(engine execution.Engine) {
	le.engine.Store(&engine)
}

func taskSandboxTarget(expID int64) sandbox.Target {
	return sandbox.Target{Scope: sandbox.ScopeTask, OwnerID: strconv.FormatInt(expID, 10)}
}

func (le *LiveEngine) taskSandbox() *sandbox.Manager {
	if le == nil {
		return nil
	}
	engine := le.engine.Load()
	if engine == nil {
		return nil
	}
	return engine.Sandbox
}

func (le *LiveEngine) stopTaskSandboxWhenIdle(expID int64) {
	if sb := le.taskSandbox(); sb != nil {
		sb.RequestIdleStop(taskSandboxTarget(expID))
	}
}

func (le *LiveEngine) keepTaskSandbox(expID int64) {
	if sb := le.taskSandbox(); sb != nil {
		sb.ClearIdleStop(taskSandboxTarget(expID))
	}
}

// PlannerPhase is a live snapshot, including for clients joining mid-round.
// An open exploration can spend most of its time without an active planner.
func (le *LiveEngine) PlannerPhase(expID int64) string {
	le.mu.Lock()
	rt := le.runtimes[expID]
	le.mu.Unlock()
	if rt == nil {
		return "idle"
	}
	rt.execMu.Lock()
	defer rt.execMu.Unlock()
	if rt.paused {
		return "paused"
	}
	if rt.plannerPhase == "" {
		return "waiting"
	}
	return rt.plannerPhase
}

func (le *LiveEngine) setPlannerPhase(rt *expRuntime, expID int64, phase string) {
	rt.execMu.Lock()
	changed := rt.plannerPhase != phase
	rt.plannerPhase = phase
	rt.execMu.Unlock()
	if changed {
		le.bc.PublishStatus(expStreamKey(expID), StreamStatus{})
	}
}

func (le *LiveEngine) Broadcaster() *Broadcaster           { return le.bc }
func (le *LiveEngine) Transcripts() *transcript.Store      { return le.transcripts }
func (le *LiveEngine) Coordinator() *intercept.Coordinator { return le.coordinator }

// RecoverOpen restarts any explorations left in "open" state across restarts.
func (le *LiveEngine) RecoverOpen(ctx context.Context) int {
	if le == nil || le.store == nil {
		return 0
	}
	// A process may have stopped after pausing a task but before publishing its notice.
	if pending, err := le.store.PendingInterruptTasks(ctx); err != nil {
		log.Printf("[live-engine] pending notices: %v", err)
	} else {
		for _, id := range pending {
			if exp, err := le.store.GetExploration(ctx, id); err == nil && uncertainPauseSummary(exp) {
				le.notifyUncertainPause(ctx, exp, "recovery")
			}
		}
	}
	var after int64
	// Limit the initial burst of decomposition, planning and worker claims.
	recovery := make(chan struct{}, 4)
	count, scanned := 0, 0
	for ctx.Err() == nil {
		page, err := le.store.OpenExplorationsAfter(ctx, after)
		if err != nil {
			log.Printf("[live-engine] recovery cursor=%d: %v", after, err)
			break
		}
		if len(page) == 0 {
			break
		}
		for _, exp := range page {
			if ctx.Err() != nil {
				return count
			}
			scanned++
			if le.startRuntime(ctx, exp, startOptions{recovery: recovery, trigger: agentrt.TriggerEvent{Kind: "start", Detail: "Task recovered"}, wakeNow: true}) {
				count++
			}
			after = exp.ID
		}
	}
	log.Printf("[live-engine] recovery scanned=%d started=%d deferred_or_active=%d", scanned, count, scanned-count)
	return count
}

// Shutdown cancels all active exploration runtimes, conversations, and main
// agent turns and waits for clean exit.
func (le *LiveEngine) Shutdown() {
	if le == nil {
		return
	}
	le.mu.Lock()
	rts := make([]*expRuntime, 0, len(le.runtimes))
	for id, rt := range le.runtimes {
		rts = append(rts, rt)
		delete(le.runtimes, id)
	}
	le.mu.Unlock()
	for _, rt := range rts {
		rt.cancelExec(agentrt.AbortServerShutdown)
		rt.cancel()
		rt.wg.Wait()
	}

	le.convMu.Lock()
	for id, c := range le.convRuns {
		if c != nil {
			c.cancel(agentrt.AbortServerShutdown)
		}
		delete(le.convRuns, id)
	}
	le.convMu.Unlock()
	le.convWG.Wait()

	le.mainMu.Lock()
	for id, c := range le.mainRuns {
		if c != nil {
			c.cancel(agentrt.AbortServerShutdown)
		}
		delete(le.mainRuns, id)
	}
	le.mainMu.Unlock()
	le.mainWG.Wait()
}

// StartConversationTurn runs fn asynchronously under a per-conversation mutex.
// Returns false if a turn is already active for convID.
func (le *LiveEngine) StartConversationTurn(rootCtx context.Context, convID int64, fn func(context.Context)) bool {
	if le == nil || convID <= 0 {
		return false
	}
	if rootCtx == nil {
		rootCtx = context.Background()
	}
	le.convMu.Lock()
	if le.convRuns[convID] != nil {
		le.convMu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancelCause(rootCtx)
	turn := &liveTurn{cancel: cancel, done: make(chan struct{})}
	le.convRuns[convID] = turn
	le.convWG.Add(1)
	le.convMu.Unlock()

	go func() {
		defer le.convWG.Done()
		defer close(turn.done)
		defer func() {
			cancel(nil)
			le.convMu.Lock()
			delete(le.convRuns, convID)
			le.convMu.Unlock()
		}()
		fn(ctx)
	}()
	return true
}

func (le *LiveEngine) StopConversation(convID int64) bool {
	if le == nil {
		return false
	}
	le.convMu.Lock()
	turn := le.convRuns[convID]
	le.convMu.Unlock()
	if turn == nil {
		return false
	}
	turn.cancel(agentrt.AbortUserCancel)
	return true
}

func (le *LiveEngine) IsConversationRunning(convID int64) bool {
	if le == nil {
		return false
	}
	le.convMu.Lock()
	_, ok := le.convRuns[convID]
	le.convMu.Unlock()
	return ok
}

// StartMainAgentTurn runs fn asynchronously under a per-exploration mutex.
func (le *LiveEngine) StartMainAgentTurn(rootCtx context.Context, expID int64, fn func(context.Context)) bool {
	if le == nil || expID <= 0 {
		return false
	}
	if rootCtx == nil {
		rootCtx = context.Background()
	}
	le.mainMu.Lock()
	if le.mainRuns[expID] != nil {
		le.mainMu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancelCause(rootCtx)
	turn := &liveTurn{cancel: cancel, done: make(chan struct{})}
	le.mainRuns[expID] = turn
	le.mainWG.Add(1)
	le.mainMu.Unlock()

	go func() {
		defer le.mainWG.Done()
		defer close(turn.done)
		defer func() {
			cancel(nil)
			le.mainMu.Lock()
			delete(le.mainRuns, expID)
			le.mainMu.Unlock()
			le.bc.PublishStatus(expStreamKey(expID), StreamStatus{})
		}()
		fn(ctx)
	}()
	return true
}

func (le *LiveEngine) StopMainAgent(expID int64) bool {
	if le == nil {
		return false
	}
	le.mainMu.Lock()
	turn := le.mainRuns[expID]
	le.mainMu.Unlock()
	if turn == nil {
		return false
	}
	turn.cancel(agentrt.AbortUserCancel)
	return true
}

func (le *LiveEngine) IsMainAgentRunning(expID int64) bool {
	if le == nil {
		return false
	}
	le.mainMu.Lock()
	_, ok := le.mainRuns[expID]
	le.mainMu.Unlock()
	return ok
}

// Side questions are request-scoped and may run concurrently for distinct
// intents. Keep each cancellation handle until its final write has returned.
func (le *LiveEngine) sideTurn(ctx context.Context, parent sidequestion.Parent) (context.Context, func()) {
	le.lifecycle.RLock()
	defer le.lifecycle.RUnlock()
	ctx, cancel := context.WithCancelCause(ctx)
	turn := &liveTurn{cancel: cancel, done: make(chan struct{})}
	le.sideMu.Lock()
	le.sideRuns[turn] = parent
	le.sideMu.Unlock()
	return ctx, func() {
		cancel(nil)
		le.sideMu.Lock()
		delete(le.sideRuns, turn)
		close(turn.done)
		le.sideMu.Unlock()
	}
}

func expStreamKey(id int64) string  { return fmt.Sprintf("exp:%d", id) }
func convStreamKey(id int64) string { return fmt.Sprintf("conv:%d", id) }

func (le *LiveEngine) emitExpActivity(ctx context.Context, expID int64, a db.Activity) {
	a.ExplorationID = expID
	ts := le.store.ExplorationGraph(expID)
	if err := ts.AppendActivity(ctx, &a); err != nil {
		log.Printf("[live-engine] append activity exp=%d err=%v", expID, err)
		return
	}
	le.bc.Publish(expStreamKey(expID), a)
}

func (le *LiveEngine) resolveTaskLLM(ctx context.Context, key string) (resolvedLLM, bool) {
	role, err := le.store.GlobalRole(ctx, key)
	if err != nil {
		log.Printf("[live-engine] resolve %s model: %v", key, err)
		return resolvedLLM{}, false
	}
	return le.resolveLLM(ctx, nil, role)
}

// Only task sessions belong in the task model preview.
func (le *LiveEngine) sessionModelDefaults(ctx context.Context) map[string]string {
	roles, err := le.store.ListRoleModels(ctx)
	if err != nil {
		return nil
	}
	engine := le.engine.Load()
	models := engine.ResolveAllPlanningModels(ctx)
	defaults := map[string]string{}
	for _, r := range roles {
		key := r.Key
		switch key {
		case "main":
			key = "mainagent"
		case "planner", "worker":
		default:
			continue
		}
		defaults[key] = engine.PreferredModel(models, db.AgentRole{Model: r.Model, Locked: r.Locked})
	}
	return defaults
}

func (le *LiveEngine) resolveLLM(ctx context.Context, chat *db.Conversation, role db.AgentRole) (resolvedLLM, bool) {
	engine := le.engine.Load()
	var pool *execution.PlanningModel
	var models []execution.PlanningModel
	var p llm.Provider
	if chat != nil && (chat.AgentKind == "auto" || chat.AgentKind == "assistant") {
		binding, err := le.store.GlobalRole(ctx, chat.AgentKind)
		if err != nil {
			return resolvedLLM{}, false
		}
		// An explicit chat choice takes precedence only on an unlocked role.
		if binding.Locked || (chat.LLMProfileID == nil && chat.InstanceModelID == "") {
			role = binding
			chat = nil
		}
	}
	if chat != nil {
		p, models = engine.ResolveChatPool(ctx, chat)
	} else {
		p, models = engine.ResolveLLMPool(ctx, role)
	}
	if p != nil && len(models) > 0 {
		pool = &models[0]
		win := pool.WindowK * 1000
		if win <= 0 {
			win = 200000
		}
		return resolvedLLM{
			Provider:     p,
			Primary:      pool,
			Model:        pool.Name,
			WindowTokens: win,
			Streaming:    pool.Stream,
			MaxTokens:    pool.MaxTokens,
		}, true
	}
	if role.Locked && role.Model != "" {
		return resolvedLLM{}, false
	}
	prov, model, ok := engine.DefaultPlannerProvider(ctx)
	return resolvedLLM{
		Provider:     prov,
		Model:        model,
		WindowTokens: 200000,
		Streaming:    true,
	}, ok
}

func (le *LiveEngine) resolveProvider(ctx context.Context, role db.AgentRole) (llm.Provider, string, int, bool) {
	res, ok := le.resolveLLM(ctx, nil, role)
	return res.Provider, res.Model, res.WindowTokens, ok
}

func (le *LiveEngine) wrapSideCtx(ctx context.Context) context.Context {
	return sidequestion.WithPublisher(intercept.WithTraceCoordinator(ctx, le.coordinator), func(snap sidequestion.Snapshot) {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = le.store.SaveSideSnapshot(sctx, snap)
	})
}

type startOptions struct {
	recovery         chan struct{}
	trigger          agentrt.TriggerEvent
	holdAutoComplete bool
	wakeNow          bool
}

// Start launches the debounced planner and dynamic worker pool for exp (idempotent).
func (le *LiveEngine) Start(rootCtx context.Context, exp *db.Exploration) {
	le.startRuntime(rootCtx, exp, startOptions{
		trigger: agentrt.TriggerEvent{Kind: "start", Detail: "Task started"},
		wakeNow: true,
	})
}

// StartResumed launches the runtime for a paused exploration that has no active
// in-memory runtime (for example after a server restart), delivering a resume
// trigger instead of a fresh start trigger.
func (le *LiveEngine) StartResumed(rootCtx context.Context, exp *db.Exploration) {
	le.startRuntime(rootCtx, exp, startOptions{
		trigger: agentrt.TriggerEvent{Kind: "resume", Detail: "Operator resumed exploration"},
		wakeNow: true,
	})
}

func (le *LiveEngine) startRuntime(rootCtx context.Context, exp *db.Exploration, opts startOptions) bool {
	if le == nil || exp == nil || le.store == nil {
		return false
	}
	if rootCtx == nil {
		rootCtx = context.Background()
	}
	le.mu.Lock()
	if _, exists := le.runtimes[exp.ID]; exists {
		le.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(rootCtx)
	rt := &expRuntime{
		ctx:         ctx,
		cancel:      cancel,
		done:        make(chan struct{}),
		wakeCh:      make(chan agentrt.TriggerEvent, 64),
		workWakeCh:  make(chan struct{}),
		workerLimit: exp.MaxWorkers,
		finalDone:   make(chan struct{}),
		works:       map[int64]context.CancelCauseFunc{},
		steerBox:    map[int64][]string{},
	}
	rt.holdAutoComplete.Store(opts.holdAutoComplete)
	rt.turbo.Store(exp.TurboMode)
	if rt.workerLimit <= 0 {
		rt.workerLimit = 3
	}
	rt.renewExec()
	rt.wg.Add(1)
	defer rt.wg.Done()
	le.runtimes[exp.ID] = rt
	le.mu.Unlock()

	ts := le.store.ExplorationGraph(exp.ID)
	deadline, isResearch, resetErr := le.store.PrepareResearchRun(ctx, exp.ID)
	if resetErr == nil {
		_, resetErr = ts.ResetRunningIntents(ctx)
	}
	current, readErr := le.store.GetExploration(ctx, exp.ID)
	if current != nil && uncertainPauseSummary(current) {
		le.notifyUncertainPause(ctx, current, "recovery")
	} else if current != nil && current.Status == "open" {
		le.deliverInterrupts(ctx, current, 0, "recovery", true)
	}
	if resetErr != nil || readErr != nil || current == nil || current.Status != "open" {
		log.Printf("[live-engine] task %d startup deferred: reset=%v read=%v", exp.ID, resetErr, readErr)
		cancel()
		le.mu.Lock()
		delete(le.runtimes, exp.ID)
		le.mu.Unlock()
		close(rt.done)
		le.stopTaskSandboxWhenIdle(exp.ID)
		return false
	}
	le.keepTaskSandbox(exp.ID)
	exp = current
	rt.turbo.Store(exp.TurboMode)
	if isResearch {
		rt.periodLimit = make(chan struct{}, 1)
	}
	if deadline > 0 {
		exp.DeadlineUnix = deadline
		rt.wg.Add(1)
		go func() {
			defer rt.wg.Done()
			timer := time.NewTimer(time.Until(time.Unix(deadline, 0)))
			defer timer.Stop()
			select {
			case <-rt.ctx.Done():
				return
			case <-timer.C:
				if cur, _ := le.store.GetExploration(rt.ctx, exp.ID); cur != nil && cur.Status == "open" {
					_ = le.Cancel(exp.ID, agentrt.AbortTaskTimeout)
				}
			}
		}()
	}

	// Workers wait for admission too. Normal starts have no admission delay.
	admitted := make(chan struct{})
	rt.wg.Add(1)
	go func() {
		defer rt.wg.Done()
		release := func() {}
		if opts.recovery != nil {
			select {
			case opts.recovery <- struct{}{}:
				release = sync.OnceFunc(func() { <-opts.recovery })
				defer release()
			case <-rt.ctx.Done():
				return
			}
		}
		close(admitted)
		le.runPlannerLoop(rt, exp.ID, release)
	}()

	// Park unused slots without polling. Shrinking the pool only affects
	// new claims. Active sessions keep their identity through settlement.
	drained := make(chan struct{}, db.MaxExplorationWorkers)
	for slot := 1; slot <= db.MaxExplorationWorkers; slot++ {
		rt.wg.Add(1)
		go func() {
			defer rt.wg.Done()
			select {
			case <-admitted:
				le.runWorkerSlot(rt, exp, slot)
			case <-rt.ctx.Done():
			}
			drained <- struct{}{}
		}()
	}

	// Stop claims, let workers settle their observations, then run a final
	// evidence review with its own budget. No new intents after deadline.
	if exp.DeadlineUnix > 0 || isResearch {
		rt.wg.Add(1)
		go func() {
			defer rt.wg.Done()
			if exp.DeadlineUnix > 0 {
				d := time.Until(time.Unix(exp.DeadlineUnix, 0))
				if isResearch {
					d -= min(time.Minute, d/10)
				}
				if d > 0 {
					t := time.NewTimer(d)
					defer t.Stop()
					select {
					case <-rt.ctx.Done():
						return
					case <-t.C:
					case <-rt.periodLimit:
					}
				}
			} else {
				select {
				case <-rt.ctx.Done():
					return
				case <-rt.periodLimit:
				}
			}
			rt.draining.Store(true)
			le.wakeWorkers(rt)
			drain := time.NewTimer(finalRoundGrace)
			defer drain.Stop()
		waitForSlots:
			for range db.MaxExplorationWorkers {
				select {
				case <-rt.ctx.Done():
					return
				case <-drained:
				case <-drain.C:
					rt.cancelWorkers(agentrt.AbortTaskTimeout)
					break waitForSlots
				}
			}
			if current, _ := le.store.GetExploration(rt.ctx, exp.ID); current != nil && current.Status == "paused" {
				if isResearch {
					return
				}
				if le.Cancel(exp.ID, agentrt.AbortTaskTimeout) == nil {
					return
				}
			}
			rt.finalRound.Store(true)
			le.Wake(exp.ID, agentrt.TriggerEvent{Kind: "timeout", Detail: "Task deadline reached; final wrap-up round"})
			grace := time.NewTimer(finalRoundGrace)
			defer grace.Stop()
			select {
			case <-rt.ctx.Done():
				return
			case <-rt.finalDone:
			case <-grace.C:
			}
			if cur, _ := le.store.GetExploration(context.Background(), exp.ID); cur != nil && (cur.Status == "open" || (!isResearch && cur.Status == "paused")) {
				le.Cancel(exp.ID, agentrt.AbortTaskTimeout)
			}
		}()
	}

	// Keep even a just-cancelled runtime discoverable until all of its
	// workers have stopped writing to the workspace.
	go func() {
		rt.wg.Wait()
		le.mu.Lock()
		if le.runtimes[exp.ID] == rt {
			delete(le.runtimes, exp.ID)
		}
		le.mu.Unlock()
		if current, err := le.store.GetExploration(context.Background(), exp.ID); err == nil && (current == nil || current.Status != "open") {
			le.stopTaskSandboxWhenIdle(exp.ID)
		}
		close(rt.done)
	}()

	// Initial wake triggers round 0 unless a completed task is reopened idle
	// to await new goals, hints, or rerun intents.
	if opts.wakeNow {
		le.Wake(exp.ID, opts.trigger)
	}
	return true
}

func (rt *expRuntime) renewExec() {
	rt.execMu.Lock()
	defer rt.execMu.Unlock()
	ctx, cancel := context.WithCancelCause(rt.ctx)
	rt.execCtx = ctx
	rt.execCancel = cancel
}

func (rt *expRuntime) currentExec() context.Context {
	rt.execMu.Lock()
	defer rt.execMu.Unlock()
	return rt.execCtx
}

func (rt *expRuntime) cancelExec(cause error) {
	rt.execMu.Lock()
	cancel := rt.execCancel
	rt.execMu.Unlock()
	if cancel != nil {
		cancel(cause)
	}
}

func (rt *expRuntime) cancelWorkers(cause error) {
	rt.workMu.Lock()
	cancels := make([]context.CancelCauseFunc, 0, len(rt.works))
	for _, c := range rt.works {
		if c != nil {
			cancels = append(cancels, c)
		}
	}
	rt.workMu.Unlock()
	for _, c := range cancels {
		c(cause)
	}
}

func (le *LiveEngine) Wake(expID int64, ev agentrt.TriggerEvent) {
	le.mu.Lock()
	rt := le.runtimes[expID]
	le.mu.Unlock()
	if rt == nil {
		return
	}
	select {
	case rt.wakeCh <- ev:
	default:
	}
}

func (le *LiveEngine) wakeWorkers(rt *expRuntime) {
	rt.slotsMu.Lock()
	close(rt.workWakeCh)
	rt.workWakeCh = make(chan struct{})
	rt.slotsMu.Unlock()
}

func (le *LiveEngine) ResizeWorkers(ctx context.Context, id int64, limit int) error {
	le.mu.Lock()
	rt := le.runtimes[id]
	le.mu.Unlock()
	if rt != nil {
		rt.slotsMu.Lock()
		defer rt.slotsMu.Unlock()
	}
	if err := le.store.ResizeExploration(ctx, id, limit); err != nil {
		return err
	}
	if rt != nil {
		rt.workerLimit = limit
		close(rt.workWakeCh)
		rt.workWakeCh = make(chan struct{})
	}
	le.bc.PublishStatus(expStreamKey(id), StreamStatus{})
	le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: id})
	return nil
}

// SetTurboMode updates Turbo mode for an open or paused exploration, updates
// the active runtime atomically for immediate PreToolUse enforcement, records
// an operator notice, and wakes the planner when running.
func (le *LiveEngine) SetTurboMode(ctx context.Context, expID int64, enabled bool) (*db.Exploration, error) {
	if le == nil || le.store == nil {
		return nil, errors.New("engine unavailable")
	}
	updated, err := le.store.SetExplorationTurboMode(ctx, expID, enabled)
	if err != nil {
		return nil, err
	}
	le.SyncTurboMode(expID, enabled)
	summary := "Operator disabled Turbo mode; trading operations follow default governance policies."
	if enabled {
		summary = "Operator enabled Turbo mode; explicitly granted execution tools may run autonomously within task authorization and enabled tool permissions."
	}
	le.emitExpActivity(context.Background(), expID, db.Activity{
		Worker:  "operator",
		Kind:    "notice",
		Summary: summary,
	})
	if updated.Status == "open" {
		le.Wake(expID, agentrt.TriggerEvent{Kind: "hint", Detail: summary})
	}
	return updated, nil
}

// SyncTurboMode mirrors a persisted Turbo mode change into the active runtime
// and broadcasts a status refresh.
func (le *LiveEngine) SyncTurboMode(expID int64, enabled bool) {
	if le == nil {
		return
	}
	le.mu.Lock()
	rt := le.runtimes[expID]
	le.mu.Unlock()
	if rt != nil {
		rt.turbo.Store(enabled)
	}
	le.bc.PublishStatus(expStreamKey(expID), StreamStatus{})
	le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: expID})
}

func (le *LiveEngine) pauseForOperator(expID int64, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "waiting for operator input"
	}
	le.emitExpActivity(context.Background(), expID, db.Activity{
		Worker:  "planner",
		Kind:    "notice",
		Summary: "Task paused for operator: " + reason,
	})
	return le.pause(expID, agentrt.AbortOperatorRequest)
}

func (le *LiveEngine) Pause(expID int64) error {
	return le.pause(expID, agentrt.AbortUserPause)
}

func (le *LiveEngine) pause(expID int64, cause *agentrt.AbortCause) error {
	requested := time.Now()
	le.mu.Lock()
	rt := le.runtimes[expID]
	le.mu.Unlock()
	if err := le.store.SetExplorationStatus(context.Background(), expID, "paused", ""); err != nil {
		return err
	}
	if rt != nil {
		rt.execMu.Lock()
		rt.paused = true
		rt.plannerPhase = "waiting"
		rt.execMu.Unlock()
		rt.cancelExec(cause)
	}
	le.stopTaskSandboxWhenIdle(expID)
	if cause == agentrt.AbortUserPause {
		le.auditControl(expID, requested, "operator", "pause", 0, 0, "", true)
	}
	le.bc.PublishStatus(expStreamKey(expID), StreamStatus{Status: "paused"})
	le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: expID, Status: "paused"})
	return nil
}

func (le *LiveEngine) Resume(expID int64) error {
	if err := le.store.SetExplorationStatus(context.Background(), expID, "open", ""); err != nil {
		return err
	}
	le.keepTaskSandbox(expID)
	le.mu.Lock()
	rt := le.runtimes[expID]
	le.mu.Unlock()
	if rt != nil {
		rt.execMu.Lock()
		rt.paused = false
		rt.execMu.Unlock()
		rt.timeoutStreakMu.Lock()
		rt.timeoutStreak = 0
		rt.timeoutStreakMu.Unlock()
		rt.renewExec()
		if exp, err := le.store.GetExploration(context.Background(), expID); err == nil && exp != nil {
			le.deliverInterrupts(context.Background(), exp, 0, "recovery", true)
		}
		le.Wake(expID, agentrt.TriggerEvent{Kind: "resume", Detail: "Operator resumed exploration"})
		le.wakeWorkers(rt)
	}
	le.bc.PublishStatus(expStreamKey(expID), StreamStatus{Status: "open"})
	le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: expID, Status: "open"})
	return nil
}

func (le *LiveEngine) Cancel(expID int64, cause error) error {
	if cause == nil {
		cause = agentrt.AbortUserCancel
	}
	le.mu.Lock()
	rt := le.runtimes[expID]
	le.mu.Unlock()
	if err := le.store.SetExplorationStatus(context.Background(), expID, "cancelled", cause.Error()); err != nil {
		return err
	}
	if rt != nil {
		rt.cancelExec(cause)
		rt.cancel()
	}
	le.stopTaskSandboxWhenIdle(expID)
	le.bc.PublishStatus(expStreamKey(expID), StreamStatus{Status: "cancelled", Summary: cause.Error()})
	le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: expID, Status: "cancelled", Summary: cause.Error()})
	return nil
}

func (le *LiveEngine) waitCancelledRuntime(ctx context.Context, expID int64, forceCancel bool) error {
	for {
		le.mu.Lock()
		old := le.runtimes[expID]
		le.mu.Unlock()
		if old == nil {
			return nil
		}
		if old.ctx != nil && old.ctx.Err() == nil {
			if !forceCancel {
				return nil
			}
			old.cancelExec(agentrt.AbortUserCancel)
			old.cancel()
		}
		if old.done == nil {
			old.wg.Wait()
			return nil
		}
		select {
		case <-old.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// reopenWithoutStart reopens a terminal task without launching Planner or Workers.
// Callers that still need to persist revisions must do so before startRestarted.
func (le *LiveEngine) reopenWithoutStart(ctx context.Context, expID int64) (*db.RestartResult, error) {
	if le == nil || le.store == nil {
		return nil, errors.New("engine unavailable")
	}
	if err := le.waitCancelledRuntime(ctx, expID, false); err != nil {
		return nil, err
	}
	res, err := le.store.RestartExploration(ctx, expID)
	if err != nil {
		return nil, err
	}
	_ = le.waitCancelledRuntime(context.Background(), expID, true)
	return res, nil
}

func (le *LiveEngine) startRestarted(rootCtx context.Context, res *db.RestartResult, wakeNow bool) {
	if le == nil || res == nil || res.Exploration == nil {
		return
	}
	fromAchieved := res.PreviousStatus == "achieved"
	le.startRuntime(rootCtx, res.Exploration, startOptions{
		trigger:          agentrt.TriggerEvent{Kind: "restart", Detail: "Operator restarted task"},
		holdAutoComplete: fromAchieved,
		wakeNow:          wakeNow,
	})
	le.bc.PublishStatus(expStreamKey(res.Exploration.ID), StreamStatus{Status: "open"})
	le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: res.Exploration.ID, Status: "open"})
}

func (le *LiveEngine) Restart(ctx, rootCtx context.Context, expID int64) (*db.Exploration, error) {
	res, err := le.reopenWithoutStart(ctx, expID)
	if err != nil {
		return nil, err
	}
	le.startRestarted(rootCtx, res, res.PreviousStatus != "achieved" || res.HasPendingWork)
	return res.Exploration, nil
}

func (le *LiveEngine) KillIntent(expID, intentID int64) error {
	return le.killIntent(expID, intentID, "operator", "")
}
func (le *LiveEngine) killIntent(expID, intentID int64, actor, reason string) (err error) {
	requested := time.Now()
	var attempt int64
	defer func() { le.auditControl(expID, requested, actor, "kill", intentID, attempt, reason, err == nil) }()
	le.mu.Lock()
	rt := le.runtimes[expID]
	le.mu.Unlock()
	if rt == nil {
		return errors.New("exploration is not active")
	}
	rt.workMu.Lock()
	cancel := rt.works[intentID]
	attempt = rt.workAttempts[intentID]
	rt.workMu.Unlock()
	if cancel == nil {
		return errors.New("intent is not currently running")
	}
	if actor == "planner" {
		cancel(agentrt.AbortPlannerKill)
	} else {
		cancel(agentrt.AbortOperatorKill)
	}
	return nil
}

func (le *LiveEngine) SteerIntent(expID, intentID int64, msg string) error {
	le.mu.Lock()
	rt := le.runtimes[expID]
	le.mu.Unlock()
	if rt == nil {
		return errors.New("exploration is not active")
	}
	if strings.TrimSpace(msg) == "" {
		return errors.New("empty steering message")
	}
	rt.workMu.Lock()
	defer rt.workMu.Unlock()
	if rt.works[intentID] == nil {
		return errors.New("intent is not currently running")
	}
	rt.steerMu.Lock()
	rt.steerBox[intentID] = append(rt.steerBox[intentID], msg)
	rt.steerMu.Unlock()
	return nil
}

func (le *LiveEngine) PauseIntent(ctx context.Context, expID, intentID int64) error {
	if le == nil || le.store == nil {
		return errors.New("engine unavailable")
	}
	le.mu.Lock()
	rt := le.runtimes[expID]
	le.mu.Unlock()
	if rt != nil {
		rt.workMu.Lock()
		cancel := rt.works[intentID]
		rt.workMu.Unlock()
		if cancel != nil {
			cancel(agentrt.AbortWorkPaused)
			le.bc.PublishStatus(expStreamKey(expID), StreamStatus{Status: "open"})
			return nil
		}
	}
	if err := le.store.ExplorationGraph(expID).SetIntentState(ctx, intentID, []string{db.StateIntentOpen}, db.StateIntentPaused, "paused by operator"); err != nil {
		return err
	}
	le.bc.PublishStatus(expStreamKey(expID), StreamStatus{Status: "open"})
	return nil
}

func (le *LiveEngine) ResumeIntent(ctx context.Context, expID, intentID int64) error {
	if le == nil || le.store == nil {
		return errors.New("engine unavailable")
	}
	if err := le.store.ExplorationGraph(expID).SetIntentState(ctx, intentID, []string{db.StateIntentPaused}, db.StateIntentOpen, ""); err != nil {
		return err
	}
	le.mu.Lock()
	rt := le.runtimes[expID]
	le.mu.Unlock()
	if rt != nil {
		le.wakeWorkers(rt)
	}
	le.bc.PublishStatus(expStreamKey(expID), StreamStatus{Status: "open"})
	return nil
}

func (le *LiveEngine) RerunIntent(ctx context.Context, expID, intentID int64) error {
	if le == nil || le.store == nil {
		return errors.New("engine unavailable")
	}
	err := le.store.ExplorationGraph(expID).SetIntentState(
		ctx,
		intentID,
		[]string{db.StateIntentBlocked, db.StateIntentStopped, db.StateIntentExhausted},
		db.StateIntentOpen,
		"",
	)
	if err != nil {
		return err
	}
	le.mu.Lock()
	rt := le.runtimes[expID]
	le.mu.Unlock()
	if rt != nil {
		le.wakeWorkers(rt)
	}
	le.bc.PublishStatus(expStreamKey(expID), StreamStatus{Status: "open"})
	return nil
}

func (le *LiveEngine) RerunBlockedIntents(ctx context.Context, expID int64) (int64, error) {
	if le == nil || le.store == nil {
		return 0, errors.New("engine unavailable")
	}
	n, err := le.store.ExplorationGraph(expID).RequeueBlockedIntents(ctx)
	if err != nil {
		return 0, err
	}
	le.mu.Lock()
	rt := le.runtimes[expID]
	le.mu.Unlock()
	if n > 0 && rt != nil {
		le.wakeWorkers(rt)
	}
	le.bc.PublishStatus(expStreamKey(expID), StreamStatus{Status: "open"})
	return n, nil
}

// IsThinkingOnlyTurn detects when the assistant's latest turn emitted only
// thinking blocks without visible text or tool calls (upstream stream stall).
func IsThinkingOnlyTurn(messages []llm.Message) bool {
	if len(messages) == 0 {
		return false
	}
	last := messages[len(messages)-1]
	if last.Role != llm.RoleAssistant || len(last.Content) == 0 {
		return false
	}
	hasThinking := false
	for _, b := range last.Content {
		switch b.Type {
		case llm.BlockThinking:
			if strings.TrimSpace(b.Thinking) != "" {
				hasThinking = true
			}
		case llm.BlockText:
			if strings.TrimSpace(b.Text) != "" {
				return false
			}
		case llm.BlockToolUse:
			return false
		}
	}
	return hasThinking
}

type steerHook struct {
	rt              *expRuntime
	intentID        int64
	inner           harness.HookRunner
	thinkingRetries int
}

func (h *steerHook) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	if h.rt != nil && h.intentID > 0 {
		h.rt.steerMu.Lock()
		msgs := h.rt.steerBox[h.intentID]
		if len(msgs) > 0 {
			h.rt.steerBox[h.intentID] = nil
		}
		h.rt.steerMu.Unlock()
		if len(msgs) > 0 {
			return true, "[Planner Course-Correction]: " + strings.Join(msgs, "\n"), nil
		}
	}
	if h.inner != nil {
		return h.inner.PreToolUse(ctx, name, input)
	}
	return false, "", nil
}

func (h *steerHook) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
	if h.inner != nil {
		h.inner.PostToolUse(ctx, name, input, result, isErr)
	}
}

func (h *steerHook) Stop(ctx context.Context, messages []llm.Message) (bool, []string, string) {
	if h.inner != nil {
		if prevent, inject, reason := h.inner.Stop(ctx, messages); prevent || len(inject) > 0 {
			return prevent, inject, reason
		}
	}
	if h.thinkingRetries < defaultThinkingRetries && IsThinkingOnlyTurn(messages) {
		h.thinkingRetries++
		// Norma treats prevent=true as a hard stop. A blocking message alone
		// continues this turn once, until another tool call enables Stop again.
		return false, []string{"Your previous turn produced only internal thinking without visible output or tool calls. Continue and either invoke a tool or summarize your verified result."}, ""
	}
	return false, nil, ""
}

// Arm a fresh timer only after the last round has returned. Events arriving
// during planning stay queued. The first event opens a fixed coalescing window.
func waitPlannerBatch(ctx context.Context, wake <-chan agentrt.TriggerEvent, idle time.Duration) []agentrt.TriggerEvent {
	timer := time.NewTimer(idle)
	defer timer.Stop()
	var first agentrt.TriggerEvent
	select {
	case <-ctx.Done():
		return nil
	case first = <-wake:
	case <-timer.C:
		first = agentrt.TriggerEvent{Kind: "heartbeat", Detail: "Periodic planner check-in"}
	}
	timer.Reset(plannerDebounce)
	batch := []agentrt.TriggerEvent{first}
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-wake:
			batch = append(batch, ev)
		case <-timer.C:
			return batch
		}
	}
}

func isHeartbeatOnly(batch []agentrt.TriggerEvent) bool {
	if len(batch) == 0 {
		return false
	}
	for _, ev := range batch {
		if ev.Kind != "heartbeat" {
			return false
		}
	}
	return true
}

func (le *LiveEngine) runPlannerLoop(rt *expRuntime, expID int64, release func()) {
	decomposed := false
	idleHeartbeats := 0
	todos := actool.NewTodoStore()
	plannerMaxTurns, plannerMaxDur := plannerRunLimits()
	for first := true; ; first = false {
		if !first {
			release()
		}
		le.setPlannerPhase(rt, expID, "waiting")
		batch := waitPlannerBatch(rt.ctx, rt.wakeCh, plannerHeartbeat)
		if len(batch) == 0 {
			return
		}
		if !isHeartbeatOnly(batch) {
			idleHeartbeats = 0
		}

		rt.execMu.Lock()
		isPaused := rt.paused
		roundCtx := rt.execCtx
		rt.execMu.Unlock()
		if isPaused || (rt.draining.Load() && !rt.finalRound.Load()) {
			continue
		}

		exp, err := le.store.GetExploration(rt.ctx, expID)
		if err != nil || (exp != nil && exp.Status == "paused") {
			// A transient read failure or concurrent pause must not leave
			// a registered runtime without a planner.
			continue
		}
		if exp == nil || exp.Status != "open" {
			return
		}
		if isHeartbeatOnly(batch) && !rt.finalRound.Load() {
			_, waiting, err := le.store.ExplorationGraph(expID).ProofWait(db.WithExecution(rt.ctx, exp.Revision, 0), 0)
			if err != nil || waiting {
				continue
			}
		}
		if rt.holdAutoComplete.Load() {
			nodes, nerr := le.store.ExplorationGraph(expID).ListNodes(rt.ctx)
			if nerr != nil {
				continue
			}
			hasOpenGoal := false
			hasActiveIntent := false
			for _, n := range nodes {
				if n.Kind == db.NodeKindGoal && n.State == db.StateGoalOpen {
					hasOpenGoal = true
					break
				}
				if n.Kind == db.NodeKindIntent && (n.State == db.StateIntentOpen || n.State == db.StateIntentRunning) {
					hasActiveIntent = true
				}
			}
			if hasOpenGoal {
				rt.holdAutoComplete.Store(false)
			} else if !hasActiveIntent && isHeartbeatOnly(batch) {
				continue
			}
		}

		res, ok := le.resolveTaskLLM(rt.ctx, "planner")
		if !ok || res.Provider == nil {
			if rt.finalRound.Load() {
				rt.finalOnce.Do(func() { close(rt.finalDone) })
				return
			}
			le.emitExpActivity(rt.ctx, expID, db.Activity{
				Worker:  "planner",
				Kind:    "error",
				IsError: true,
				Summary: "No LLM provider configured for planner",
			})
			continue
		}

		isFinal := rt.finalRound.Load()
		exp.TurboMode = rt.turbo.Load()
		execCtx := llmrec.WithAttribution(
			intercept.WithContextInfo(
				le.wrapSideCtx(agentrt.WithTaskClock(roundCtx, agentrt.TaskClock{
					DeadlineUnix: exp.DeadlineUnix,
					Final:        isFinal,
				})),
				intercept.ContextInfo{
					ProjectID:     exp.ProjectID,
					ExplorationID: exp.ID,
					Worker:        "planner",
					TurboMode:     exp.TurboMode,
					TurboCheck:    rt.turbo.Load,
					EmitActivity: func(act db.Activity) {
						le.emitExpActivity(context.Background(), expID, act)
					},
				},
			),
			llmrec.Attribution{ProjectID: exp.ProjectID, Worker: "planner"},
		)

		execCtx = db.WithExecution(execCtx, exp.Revision, 0)
		execCtx = le.meterPeriod(execCtx, rt, expID, isFinal)
		if !decomposed && !isFinal {
			ts := le.store.ExplorationGraph(expID)
			nodes, _ := ts.ListNodes(execCtx)
			hasGoals := false
			for _, n := range nodes {
				if n.Kind == db.NodeKindGoal && n.Origin == "goals" {
					hasGoals = true
					break
				}
			}
			if !hasGoals {
				le.setPlannerPhase(rt, expID, "decomposing")
				selection, err := le.store.EffectiveSessionTools(execCtx, exp.ProjectID, "goals")
				if err != nil {
					log.Printf("[live-engine] goals exp=%d tool settings: %v", expID, err)
					continue
				}
				goals := res
				if selection.Allows("set_goals") || selection.Allows("set_constraints") {
					var available bool
					goals, available = le.resolveTaskLLM(execCtx, "goals")
					if !available || goals.Provider == nil {
						le.emitExpActivity(execCtx, expID, db.Activity{Worker: "goals", Kind: "error", IsError: true, Summary: "No LLM provider configured for goal decomposition"})
						continue
					}
				}
				info := intercept.ContextInfoFrom(execCtx)
				info.Worker = "goals"
				goalCtx := llmrec.WithAttribution(intercept.WithContextInfo(execCtx, info), llmrec.Attribution{ProjectID: exp.ProjectID, Worker: info.Worker})
				goalDesc := exp.Description
				if runCtx, cerr := le.store.ActiveRunContext(execCtx, exp.ID, exp.Revision); cerr == nil && runCtx != "" {
					goalDesc += runCtx
				}
				_ = agentrt.DecomposeGoalsWithLocale(goalCtx, goals.Provider, goalDesc, exp.Goal, exp.OutputLocale, ts, selection, execution.AssemblyConfig{
					CurrentEngine: le.engine.Load,
					Store:         le.store, DataDir: le.engine.Load().DataDir, Sandbox: le.engine.Load().Sandbox, TaskID: exp.ID, ProjectID: exp.ProjectID,
					OnSkillLoad: func(id int64, name string) {
						_ = le.store.RecordReactSkillUse(goalCtx, exp.ProjectID, id, name, "goals", fmt.Sprintf("exp-%d", exp.ID))
					},
				}, guard.New(le.coordinator, nil))
			}
			if execCtx.Err() != nil {
				continue
			}
			decomposed = true
		}

		if isFinal {
			le.setPlannerPhase(rt, expID, "finalizing")
		} else {
			le.setPlannerPhase(rt, expID, "planning")
		}
		le.compactor.SetProvider(res.Provider, res.Model)
		planner := agentrt.NewPlanner(agentrt.PlannerConfig{
			CurrentEngine:          le.engine.Load,
			KnowledgeIndex:         le.engine.Load().KnowledgeIndex(exp.ProjectID),
			Todos:                  todos,
			Store:                  le.store,
			Sandbox:                le.engine.Load().Sandbox,
			Provider:               res.Provider,
			Model:                  res.Model,
			DataDir:                le.engine.Load().DataDir,
			Transcripts:            le.transcripts,
			WindowTokens:           res.WindowTokens,
			MaxTurns:               plannerMaxTurns,
			MaxDuration:            plannerMaxDur,
			NonStreaming:           func() bool { return !res.Streaming },
			NoaEnabled:             noaEnabled,
			MaxTokens:              func() int { return res.MaxTokens },
			Hooks:                  guard.New(le.coordinator, &steerHook{}),
			Compactor:              le.compactor,
			SkipCompletionPrecheck: rt.holdAutoComplete.Load(),
			KillWork:               func(id int64, reason string) error { return le.killIntent(expID, id, "planner", reason) },
			SteerWork:              func(id int64, m string) error { return le.SteerIntent(expID, id, m) },
			PauseTask:              func(reason string) error { return le.pauseForOperator(expID, reason) },
		})

		beforeNodeCount := 0
		if nodes, nerr := le.store.ExplorationGraph(expID).ListNodes(execCtx); nerr == nil {
			beforeNodeCount = len(nodes)
		}

		le.emitExpActivity(execCtx, expID, db.Activity{Kind: "round", Worker: "planner", Summary: fmt.Sprintf("Round %d · %s", exp.RoundNo+1, batch[0].Kind)})
		goalMet, summary, _, planErr := planner.Plan(execCtx, exp, batch, func(a db.Activity) {
			if !isFinal && a.Kind == "tool_use" {
				if a.Tool == "prove_goal" {
					le.setPlannerPhase(rt, expID, "verifying")
				} else {
					le.setPlannerPhase(rt, expID, "planning")
				}
			}
			le.emitExpActivity(context.Background(), expID, a)
		})
		if planErr != nil && rt.ctx.Err() == nil && !errors.Is(execCtx.Err(), context.Canceled) {
			log.Printf("[live-engine] planner exp=%d error: %v", expID, planErr)
		}
		if execCtx.Err() != nil {
			continue
		}
		if goalMet {
			engine := le.engine.Load()
			if err := le.store.SetExplorationStatus(execution.WithTaskReports(db.WithExecution(execCtx, exp.Revision, 0), engine.DataDir, engine.Sandbox), expID, "achieved", summary); err != nil {
				log.Printf("[live-engine] planner exp=%d completion: %v", expID, err)
				continue
			}
			le.bc.PublishStatus(expStreamKey(expID), StreamStatus{Status: "achieved", Summary: summary})
			le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: expID, Status: "achieved", Summary: summary})
			select {
			case le.scheduleWake <- struct{}{}:
			default:
			}
			le.stopTaskSandboxWhenIdle(expID)
			rt.finalOnce.Do(func() { close(rt.finalDone) })
			rt.cancel()
			return
		}
		if isFinal {
			rt.finalOnce.Do(func() { close(rt.finalDone) })
			return
		}
		if isHeartbeatOnly(batch) {
			if cur, cerr := le.store.GetExploration(rt.ctx, expID); cerr == nil && cur != nil && cur.Status == "open" {
				if nodes, nerr := le.store.ExplorationGraph(expID).ListNodes(rt.ctx); nerr == nil {
					hasActiveIntent := false
					for _, n := range nodes {
						if n.Kind == db.NodeKindIntent && (n.State == db.StateIntentOpen || n.State == db.StateIntentRunning) {
							hasActiveIntent = true
							break
						}
					}
					if !hasActiveIntent && len(nodes) <= beforeNodeCount {
						idleHeartbeats++
						if idleHeartbeats >= 2 {
							idleHeartbeats = 0
							_ = le.pauseForOperator(expID, "No progress across consecutive idle heartbeats with no active workers; paused to avoid idle token usage.")
							continue
						}
					} else {
						idleHeartbeats = 0
					}
				}
			}
		}
		le.wakeWorkers(rt)
	}
}

func (le *LiveEngine) runWorkerSlot(rt *expRuntime, exp *db.Exploration, slot int) {
	ts := le.store.ExplorationGraph(exp.ID)
	name := fmt.Sprintf("work#%d", slot)
	for rt.ctx.Err() == nil {
		rt.slotsMu.RLock()
		if rt.draining.Load() {
			rt.slotsMu.RUnlock()
			return
		}
		wake := rt.workWakeCh
		enabled := slot <= rt.workerLimit
		rt.execMu.Lock()
		paused := rt.paused
		rt.execMu.Unlock()
		var intent *db.ExplorationNode
		if enabled && !paused {
			intent, _ = ts.ClaimNextIntent(db.WithExecution(rt.ctx, exp.Revision, 0), name)
		}
		rt.slotsMu.RUnlock()
		if intent != nil {
			le.bc.PublishStatus(expStreamKey(exp.ID), StreamStatus{Status: "open"})
			le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: exp.ID, Status: "open"})
			le.executeClaimedIntent(rt, exp, intent, name)
			continue
		}
		var retry <-chan time.Time
		if enabled && !paused {
			retry = time.After(2 * time.Second)
		}
		select {
		case <-rt.ctx.Done():
			return
		case <-wake:
		case <-retry:
		}
	}
}

func (le *LiveEngine) executeClaimedIntent(rt *expRuntime, exp *db.Exploration, intent *db.ExplorationNode, workerName string) {
	ts := le.store.ExplorationGraph(exp.ID)
	workerMaxTurns, workerMaxDur := workerRunLimits()
	// Keep the same cancellation handle registered during backoff. A
	// pause, kill or deadline cannot be undone by a later retry.
	work, cancel := context.WithCancelCause(rt.currentExec())
	rt.workMu.Lock()
	rt.works[intent.ID] = cancel
	if rt.workAttempts == nil {
		rt.workAttempts = make(map[int64]int64)
	}
	rt.workAttempts[intent.ID] = intent.AttemptID
	rt.workMu.Unlock()
	defer func() {
		cancel(nil)
		rt.workMu.Lock()
		delete(rt.works, intent.ID)
		delete(rt.workAttempts, intent.ID)
		rt.steerMu.Lock()
		delete(rt.steerBox, intent.ID)
		rt.steerMu.Unlock()
		rt.workMu.Unlock()
	}()

	// A transient model failure must not reset this intent's nudge budget.
	hook := &steerHook{rt: rt, intentID: intent.ID}
	state, event, detail := db.StateIntentBlocked, "blocked", "no LLM provider configured"
	var terminal harness.TerminalReason
	for attempt := 0; work.Err() == nil; attempt++ {
		if rt.draining.Load() {
			cancel(agentrt.AbortTaskTimeout)
			break
		}
		var res resolvedLLM
		if intent.Origin != db.NativeIntentOrigin {
			var ok bool
			res, ok = le.resolveTaskLLM(work, "worker")
			if !ok || res.Provider == nil {
				break
			}
		}
		turboNow := rt.turbo.Load()
		expSnapshot := *exp
		expSnapshot.TurboMode = turboNow
		wCtx := le.meterPeriod(work, rt, exp.ID, false)
		wCtx = llmrec.WithAttribution(
			intercept.WithContextInfo(
				le.wrapSideCtx(agentrt.WithTaskClock(wCtx, agentrt.TaskClock{DeadlineUnix: exp.DeadlineUnix})),
				intercept.ContextInfo{
					ProjectID:     exp.ProjectID,
					ExplorationID: exp.ID,
					IntentID:      intent.ID,
					Worker:        workerName,
					TurboMode:     turboNow,
					TurboCheck:    rt.turbo.Load,
					EmitActivity: func(act db.Activity) {
						act.AttemptID = intent.AttemptID
						le.emitExpActivity(context.Background(), exp.ID, act)
					},
				},
			),
			llmrec.Attribution{ProjectID: exp.ProjectID, Worker: workerName},
		)
		worker := le.workerExecutor(&expSnapshot, intent, workerName, res, hook, workerMaxTurns, workerMaxDur)
		summary, _, reason, runErr := worker.Execute(wCtx, &expSnapshot, intent, workerName, func(a db.Activity) {
			a.AttemptID = intent.AttemptID
			le.emitExpActivity(context.Background(), exp.ID, a)
		})
		terminal = reason
		if work.Err() != nil {
			break
		}
		if intent.Origin != db.PriceIntentOrigin && intent.Origin != db.NativeIntentOrigin && reason == harness.ReasonModelError && execution.TransientModelError(runErr) &&
			execution.WaitModelRetry(work, attempt) {
			continue
		}
		state, event, detail = workerOutcome(reason, runErr, summary)
		break
	}
	cause := ""
	if work.Err() != nil {
		state = cancelledIntentState(context.Cause(work))
		cause, _, detail, _ = agentrt.AbortReason(work)
		event = "cancelled"
	} else if terminal == harness.ReasonTimeout {
		cause = "worker_timeout"
	}
	settlement := db.WithExecution(context.Background(), intent.Revision, intent.AttemptID)
	if ac, ok := context.Cause(work).(*agentrt.AbortCause); ok && ac.PauseID != "" {
		settlement = db.WithCascadePause(settlement, ac.PauseID)
	}
	if err := ts.SetIntentStateWithCause(settlement, intent.ID, []string{db.StateIntentRunning}, state, detail, cause); err != nil {
		log.Printf("[live-engine] exp=%d intent=%d settle: %v", exp.ID, intent.ID, err)
		return
	}
	if le.holdUncertainPause(rt, exp.ID, cause) {
		return
	}
	le.deliverInterrupts(context.Background(), exp, intent.AttemptID, cause, true)
	if tripped, limit := le.recordWorkerOutcomeForStreak(rt, exp.ID, state, cause); tripped {
		_ = le.pauseForOperator(exp.ID, fmt.Sprintf("Worker timed out %d times consecutively without new confirmed progress; paused to avoid an infinite retry loop.", limit))
		return
	}
	le.bc.PublishStatus(expStreamKey(exp.ID), StreamStatus{})
	le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: exp.ID})
	if rt.ctx.Err() == nil && state != db.StateIntentOpen && !rt.draining.Load() {
		le.Wake(exp.ID, agentrt.TriggerEvent{Kind: event, IntentID: intent.ID, Detail: detail})
	}
}

func (le *LiveEngine) workerExecutor(exp *db.Exploration, intent *db.ExplorationNode, workerName string, res resolvedLLM, hook *steerHook, workerMaxTurns int, workerMaxDur time.Duration) agentrt.WorkerExecutor {
	if intent.Origin == db.NativeIntentOrigin {
		return &nativeExecutor{le: le, limit: workerMaxDur}
	}
	if intent.Origin == db.PriceIntentOrigin {
		return &priceExecutor{le: le, limit: workerMaxDur, model: res.Primary}
	}
	return agentrt.NewWorker(agentrt.WorkerConfig{
		CurrentEngine:  le.engine.Load,
		KnowledgeIndex: le.engine.Load().KnowledgeIndex(exp.ProjectID),
		Store:          le.store,
		Sandbox:        le.engine.Load().Sandbox,
		Provider:       res.Provider,
		Model:          res.Model,
		DataDir:        le.engine.Load().DataDir,
		Transcripts:    le.transcripts,
		WindowTokens:   res.WindowTokens,
		MaxTurns:       workerMaxTurns,
		MaxDuration:    workerMaxDur,
		NonStreaming:   func() bool { return !res.Streaming },
		NoaEnabled:     noaEnabled,
		MaxTokens:      func() int { return res.MaxTokens },
		Hooks:          guard.New(le.coordinator, hook),
		NotifyWake: func() {
			le.Wake(exp.ID, agentrt.TriggerEvent{Kind: "hint", IntentID: intent.ID, Detail: "Worker added a strategic hint"})
		},
	})

}

// Pausing the entire exploration suspends dispatch. Its unfinished work must
// be claimable after resume. Only an explicit per-intent pause stays paused.
func workerOutcome(reason harness.TerminalReason, runErr error, summary string) (string, string, string) {
	switch {
	case reason == harness.ReasonTimeout || reason == harness.ReasonMaxTurns:
		return db.StateIntentExhausted, "exhausted", strings.TrimSpace(string(reason) + " " + summary)
	case runErr != nil:
		return db.StateIntentBlocked, "blocked", runErr.Error()
	case reason != harness.ReasonCompleted:
		return db.StateIntentBlocked, "blocked", string(reason)
	default:
		return db.StateIntentDone, "done", summary
	}
}

func cancelledIntentState(cause error) string {
	if ac, ok := cause.(*agentrt.AbortCause); ok && ac.Code == agentrt.AbortCascadePause.Code {
		return db.StateIntentOpen
	}
	switch cause {
	case agentrt.AbortUserPause, agentrt.AbortOperatorRequest, agentrt.AbortCascadePause, agentrt.AbortPeriodPause, agentrt.AbortServerShutdown:
		return db.StateIntentOpen
	case agentrt.AbortTaskTimeout:
		return db.StateIntentExhausted
	case agentrt.AbortWorkPaused:
		return db.StateIntentPaused
	default:
		return db.StateIntentStopped
	}
}

// RuntimeCounts returns active exploration, conversation, and MainAgent turn counts.
func (le *LiveEngine) RuntimeCounts() (activeExplorations, activeConversations, activeMainAgents int) {
	if le == nil {
		return 0, 0, 0
	}
	le.mu.Lock()
	activeExplorations = len(le.runtimes)
	le.mu.Unlock()

	le.convMu.Lock()
	activeConversations = len(le.convRuns)
	le.convMu.Unlock()

	le.mainMu.Lock()
	activeMainAgents = len(le.mainRuns)
	le.mainMu.Unlock()

	return activeExplorations, activeConversations, activeMainAgents
}
