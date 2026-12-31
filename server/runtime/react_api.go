package runtimeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/guard"
	"github.com/wingbywings/Aegiss/internal/intercept"
	"github.com/wingbywings/Aegiss/internal/kalshi"
	"github.com/wingbywings/Aegiss/internal/polymarket"
	"github.com/wingbywings/Aegiss/internal/wdk"
	"github.com/wingbywings/Aegiss/llmrec"
	"github.com/wingbywings/Aegiss/sidequestion"
	"github.com/wingbywings/Aegiss/skills"
)

func (a *aegissAPI) registerReactRuntime(mux *http.ServeMux) {
	a.registerWorkbench(mux)
	mux.HandleFunc("POST /api/v1/explorations/{id}/native-jobs", a.auth(a.withWorkspace(a.nativeJobs)))
	mux.HandleFunc("GET /api/v1/explorations/{id}/native-jobs", a.auth(a.nativeJobs))
	mux.HandleFunc("POST /api/v1/explorations/{id}/price-comparisons", a.auth(a.withWorkspace(a.priceComparisons)))
	mux.HandleFunc("GET /api/v1/explorations/{id}/price-comparisons", a.auth(a.priceComparisons))
	mux.HandleFunc("GET /api/v1/explorations/{id}/pause-report", a.auth(a.pauseReport))
	mux.HandleFunc("GET /api/v1/projects/{project}/pause-metrics", a.auth(a.pauseMetrics))
	mux.HandleFunc("GET /api/v1/explorations/{id}/attempts", a.auth(a.listAttempts))
	mux.HandleFunc("GET /api/v1/explorations/{id}/receipts", a.auth(a.listReceipts))
	mux.HandleFunc("POST /api/v1/explorations/{id}/receipts/{receipt}/review", a.auth(a.reviewReceipt))
	mux.HandleFunc("GET /api/v1/explorations/{id}/revisions", a.auth(a.listRevisions))
	mux.HandleFunc("GET /api/v1/explorations/{id}/deliveries/{goal}/{fact}", a.auth(a.downloadDelivery))
	mux.HandleFunc("POST /api/v1/explorations/{id}/goals/{goal}/decision", a.auth(a.decideGoal))
	mux.HandleFunc("GET /api/v1/projects/{project}/worker-trade-tools", a.auth(a.getWorkerTradeTools))
	mux.HandleFunc("GET /api/v1/explorations", a.auth(a.listExplorations))
	mux.HandleFunc("POST /api/v1/explorations", a.auth(a.withWorkspace(a.createExploration)))
	mux.HandleFunc("POST /api/v1/explorations/{id}/artifacts/import", a.auth(a.withWorkspace(a.importArtifacts)))
	mux.HandleFunc("POST /api/v1/explorations/{id}/files/upload", a.auth(a.withWorkspace(a.uploadTaskFiles)))
	mux.HandleFunc("DELETE /api/v1/explorations/{id}", a.auth(a.deleteExploration))
	mux.HandleFunc("GET /api/v1/explorations/{id}", a.auth(a.getExploration))
	mux.HandleFunc("PATCH /api/v1/explorations/{id}", a.auth(a.updateExploration))
	mux.HandleFunc("PATCH /api/v1/explorations/{id}/workers", a.auth(a.resizeExploration))
	mux.HandleFunc("PATCH /api/v1/explorations/{id}/turbo", a.auth(a.setExplorationTurbo))
	mux.HandleFunc("POST /api/v1/explorations/{id}/goals", a.auth(a.addExplorationGoal))
	mux.HandleFunc("GET /api/v1/explorations/{id}/graph", a.auth(a.getExplorationGraph))
	mux.HandleFunc("GET /api/v1/explorations/{id}/worker-history", a.auth(a.listWorkerHistory))
	mux.HandleFunc("GET /api/v1/explorations/{id}/activities", a.auth(a.listExplorationActivities))
	mux.HandleFunc("GET /api/v1/explorations/{id}/activity-summary", a.auth(a.getExplorationActivitySummary))
	mux.HandleFunc("GET /api/v1/explorations/{id}/events", a.auth(a.streamExplorationEvents))
	mux.HandleFunc("POST /api/v1/explorations/{id}/pause", a.auth(a.pauseExploration))
	mux.HandleFunc("POST /api/v1/explorations/{id}/resume", a.auth(a.withWorkspace(a.resumeExploration)))
	mux.HandleFunc("POST /api/v1/explorations/{id}/cancel", a.auth(a.cancelExploration))
	mux.HandleFunc("POST /api/v1/explorations/{id}/restart", a.auth(a.withWorkspace(a.restartExploration)))
	mux.HandleFunc("POST /api/v1/explorations/{id}/chat", a.auth(a.withWorkspace(a.chatExplorationMain)))
	mux.HandleFunc("POST /api/v1/explorations/{id}/chat/stop", a.auth(a.stopExplorationMain))
	mux.HandleFunc("POST /api/v1/explorations/{id}/intents/{intent}/steer", a.auth(a.steerExplorationIntent))
	mux.HandleFunc("POST /api/v1/explorations/{id}/intents/{intent}/kill", a.auth(a.killExplorationIntent))
	mux.HandleFunc("POST /api/v1/explorations/{id}/intents/{intent}/pause", a.auth(a.pauseExplorationIntent))
	mux.HandleFunc("POST /api/v1/explorations/{id}/intents/{intent}/resume", a.auth(a.resumeExplorationIntent))
	mux.HandleFunc("POST /api/v1/explorations/{id}/intents/{intent}/rerun", a.auth(a.rerunExplorationIntent))
	mux.HandleFunc("POST /api/v1/explorations/{id}/intents/rerun-blocked", a.auth(a.rerunBlockedExplorationIntents))
	mux.HandleFunc("POST /api/v1/explorations/{id}/side-questions/evidence", a.auth(a.previewSideEvidence))
	mux.HandleFunc("GET /api/v1/explorations/{id}/side-questions", a.auth(a.listExplorationSideQuestions))
	mux.HandleFunc("POST /api/v1/explorations/{id}/side-questions", a.auth(a.askExplorationSideQuestion))
	mux.HandleFunc("GET /api/v1/events/stream", a.auth(a.streamGlobalEvents))
	mux.HandleFunc("GET /api/v1/logs", a.auth(a.getServerLogs))
	mux.HandleFunc("GET /api/v1/logs/stream", a.auth(a.streamServerLogs))
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, event string, v any) {
	b, _ := json.Marshal(v)
	if event != "" {
		fmt.Fprintf(w, "event: %s\n", event)
	}
	fmt.Fprintf(w, "data: %s\n\n", b)
	flusher.Flush()
}

func (a *aegissAPI) listExplorations(w http.ResponseWriter, r *http.Request) {
	items, err := a.store.ListExplorations(r.Context(), queryProjectID(r))
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items})
}

type explorationRequest struct {
	Dependencies     []db.DependencyChoice `json:"dependencies,omitempty"`
	Acceptance       db.Acceptance         `json:"acceptance,omitempty"`
	Triggers         []db.TriggerConfig    `json:"triggers,omitempty"`
	EnableTriggers   bool                  `json:"enable_triggers,omitempty"`
	upload           *taskUpload
	ProjectID        int64  `json:"project_id"`
	TaskID           *int64 `json:"task_id"`
	Description      string `json:"description"`
	Goal             string `json:"goal"`
	MaxWorkers       int    `json:"max_workers"`
	DeadlineUnix     int64  `json:"deadline_unix"`
	AutoStart        *bool  `json:"auto_start"`
	OutputLocale     string `json:"output_locale,omitempty"`
	TurboMode        bool   `json:"turbo_mode,omitempty"`
	RestrictedWrites bool   `json:"restricted_writes,omitempty"`
}

func requestLocale(r *http.Request) string {
	if r == nil {
		return ""
	}
	return agentrt.NormalizeLocale(r.Header.Get("X-Aegiss-Locale"))
}

func (a *aegissAPI) createExploration(w http.ResponseWriter, r *http.Request) {
	var req explorationRequest
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media == "multipart/form-data" {
		batch, err := a.readTaskUpload(w, r, "", &req)
		if err != nil {
			taskFileError(w, err)
			return
		}
		req.upload = batch
	} else if !aegissDecode(w, r, &req) {
		return
	}
	if req.OutputLocale == "" {
		req.OutputLocale = requestLocale(r)
	} else {
		req.OutputLocale = agentrt.NormalizeLocale(req.OutputLocale)
	}
	if r.PathValue("project") != "" {
		project, ok := aegissID(w, r, "project")
		if !ok {
			return
		}
		if req.ProjectID != 0 && req.ProjectID != project {
			aegissError(w, 400, "project_mismatch")
			return
		}
		req.ProjectID = project
	}
	if req.ProjectID == 0 {
		req.ProjectID = queryProjectID(r)
	}
	if req.ProjectID <= 0 || strings.TrimSpace(req.Goal) == "" {
		aegissError(w, http.StatusBadRequest, "project_id_and_goal_required")
		return
	}
	if req.TurboMode && req.RestrictedWrites {
		aegissError(w, http.StatusUnprocessableEntity, "restricted_writes_conflicts_with_turbo")
		return
	}
	exp, err := a.launchExploration(r.Context(), req)
	if err != nil {
		if req.upload != nil || len(req.Dependencies) > 0 || errors.Is(err, db.ErrResearch) {
			taskFileError(w, err)
			return
		}
		aegissError(w, http.StatusBadRequest, err.Error())
		return
	}
	aegissJSON(w, http.StatusCreated, exp)
}

// Both the workbench and the chat expert publish the same events and start
// tasks under the application lifetime, independent of the initiating turn.
func (a *aegissAPI) launchExploration(ctx context.Context, req explorationRequest) (*db.Exploration, error) {
	paused := req.AutoStart != nil && !*req.AutoStart
	b := a.taskInputs(ctx, req.upload)
	b.Dependencies = req.Dependencies
	if err := validateAcceptance(req.Acceptance); err != nil {
		return nil, err
	}
	if req.TurboMode && req.RestrictedWrites {
		return nil, errors.New("cannot enable turbo_mode when restricted_writes is true")
	}
	now := time.Now()
	seenKinds := make(map[string]bool, len(req.Triggers))
	for _, tc := range req.Triggers {
		if seenKinds[tc.Kind] {
			return nil, fmt.Errorf("%w: duplicate trigger kind", db.ErrResearch)
		}
		seenKinds[tc.Kind] = true
		if tc.TurboMode && req.RestrictedWrites {
			return nil, fmt.Errorf("%w: cannot enable trigger turbo_mode when restricted_writes is true", db.ErrResearch)
		}
		if err := tc.ValidateTriggerConfig(now); err != nil {
			return nil, err
		}
	}
	exp, err := a.store.CreateExplorationWithPolicy(ctx, req.ProjectID, req.TaskID, req.Description, req.Goal, req.MaxWorkers, req.DeadlineUnix, paused, &b.TaskFileBatch, agentrt.NormalizeLocale(req.OutputLocale), req.TurboMode, req.RestrictedWrites, req.Acceptance)
	b.finish(err == nil)
	if err != nil {
		return nil, err
	}
	for _, tc := range req.Triggers {
		tc.Revision = 0
		saved, terr := a.store.SaveTaskTrigger(ctx, req.ProjectID, exp.ID, tc, now)
		if terr != nil {
			return exp, terr
		}
		if req.EnableTriggers && tc.Kind != "manual" && !saved.Enabled {
			if _, serr := a.store.SwitchTaskTrigger(ctx, req.ProjectID, saved.ID, saved.Revision, true, now); serr != nil {
				return exp, serr
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if !paused {
		a.live.Start(a.appCtx, exp)
	}
	a.broadcaster.PublishGlobal(GlobalEvent{
		Type:          "exploration_status",
		ExplorationID: exp.ID,
		Status:        exp.Status,
		Summary:       exp.Goal,
	})
	return exp, nil
}

type explorationDetailResponse struct {
	*db.Exploration
	EnabledTradeTools      []string `json:"enabled_trade_tools"`
	TradeWritesBlockReason string   `json:"trade_writes_block_reason,omitempty"`
}

func (a *aegissAPI) enabledWorkerTradeTools(ctx context.Context, projectID int64) []string {
	out := make([]string, 0, 4)
	if a.store == nil || projectID <= 0 {
		return out
	}
	selection, err := a.store.EffectiveSessionTools(ctx, projectID, "worker")
	if err != nil {
		return out
	}
	grantedSkills, err := a.store.AgentSkills(ctx, projectID, "worker", 0)
	if err != nil {
		return out
	}
	enabledBuiltins := make(map[string]bool, len(grantedSkills))
	for _, item := range grantedSkills {
		if item.Builtin && item.Manifest.Name != "" {
			enabledBuiltins[item.Manifest.Name] = true
		}
	}
	for _, spec := range []struct {
		tool  string
		skill string
	}{
		{kalshi.TradeToolName, skills.KalshiName},
		{polymarket.TradeToolName, skills.PolymarketName},
		{wdk.TradeToolName, skills.TetherWDKName},
		{wdk.WalletToolName, skills.TetherWDKName},
	} {
		if enabledBuiltins[spec.skill] && execution.SessionToolAllowed(selection, "worker", spec.tool) {
			out = append(out, spec.tool)
		}
	}
	return out
}

func (a *aegissAPI) getWorkerTradeTools(w http.ResponseWriter, r *http.Request) {
	projectID, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"enabled_trade_tools": a.enabledWorkerTradeTools(r.Context(), projectID),
	})
}

func (a *aegissAPI) getExploration(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	exp, err := a.store.GetExploration(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if exp == nil {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	aegissJSON(w, http.StatusOK, explorationDetailResponse{
		Exploration:            exp,
		EnabledTradeTools:      a.enabledWorkerTradeTools(r.Context(), exp.ProjectID),
		TradeWritesBlockReason: a.store.SensitiveWriteBlockReason(r.Context(), exp.ProjectID, exp.ID),
	})
}

func (a *aegissAPI) updateExploration(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Revision    int64   `json:"revision"`
		Goal        *string `json:"goal"`
		Description *string `json:"description"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Goal == nil && req.Description == nil {
		aegissError(w, http.StatusUnprocessableEntity, "goal_or_description_required")
		return
	}
	if req.Goal != nil && !boundedText(strings.TrimSpace(*req.Goal), 12000) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_goal")
		return
	}
	if req.Description != nil && *req.Description != "" && !boundedText(*req.Description, 24000) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_description")
		return
	}
	if req.Revision < 1 {
		aegissError(w, 422, "revision_required")
		return
	}
	edit, err := a.store.ReviseExploration(r.Context(), id, db.ExplorationEdit{Goal: req.Goal, Description: req.Description, Expected: req.Revision})
	if errors.Is(err, db.ErrAegissStale) {
		current, _ := a.store.GetExploration(r.Context(), id)
		aegissJSON(w, 409, map[string]any{"error": "stale_revision", "current": current})
		return
	}
	if errors.Is(err, db.ErrExplorationNotFound) {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	a.applyExplorationEdit(edit)
	aegissJSON(w, http.StatusOK, edit.Task)
}

func (a *aegissAPI) resizeExploration(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Max int `json:"max_workers"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Max < 1 || req.Max > db.MaxExplorationWorkers {
		aegissError(w, 422, "invalid_worker_limit")
		return
	}
	if err := a.live.ResizeWorkers(r.Context(), id, req.Max); err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]int{"max_workers": req.Max})
}

func (a *aegissAPI) setExplorationTurbo(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		TurboMode *bool `json:"turbo_mode"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.TurboMode == nil {
		aegissError(w, http.StatusUnprocessableEntity, "turbo_mode_required")
		return
	}
	updated, err := a.live.SetTurboMode(r.Context(), id, *req.TurboMode)
	if errors.Is(err, db.ErrExplorationNotFound) {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	if errors.Is(err, db.ErrAegissStale) {
		aegissError(w, http.StatusConflict, "active_exploration_required")
		return
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, explorationDetailResponse{
		Exploration:            updated,
		EnabledTradeTools:      a.enabledWorkerTradeTools(r.Context(), updated.ProjectID),
		TradeWritesBlockReason: a.store.SensitiveWriteBlockReason(r.Context(), updated.ProjectID, updated.ID),
	})
}

func (a *aegissAPI) addExplorationGoal(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Acceptance db.Acceptance `json:"acceptance"`
		Summary    string        `json:"summary"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	goal := strings.TrimSpace(req.Summary)
	if !boundedText(goal, 3000) || goal == "" {
		aegissError(w, 422, "invalid_goal")
		return
	}
	payload := map[string]any{"summary": goal}
	if req.Acceptance != (db.Acceptance{}) {
		if err := validateAcceptance(req.Acceptance); err != nil {
			aegissError(w, 422, "invalid_acceptance")
			return
		}
		payload["acceptance"] = req.Acceptance
	}
	node, err := a.store.ExplorationGraph(id).AddNode(r.Context(), db.NodeKindGoal, payload, 0, db.StateGoalOpen, "user")
	if err != nil {
		aegissError(w, 409, "active_exploration_required")
		return
	}
	a.live.Wake(id, agentrt.TriggerEvent{Kind: "goal", Goals: []string{goal}})
	a.broadcaster.PublishStatus(expStreamKey(id), StreamStatus{Status: "open"})
	aegissJSON(w, http.StatusCreated, map[string]int64{"id": node})
}

func (a *aegissAPI) getExplorationGraph(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	ts := a.store.ExplorationGraph(id)
	nodes, err := ts.ListNodes(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	edges, err := ts.ListEdges(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	constraints, err := ts.ListConstraints(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	approvals, err := ts.ApprovalStates(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	deliveries, err := ts.DeliveryList(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"deliveries":      deliveries,
		"goal_checks":     db.IndexEvidence(nodes, edges).GoalChecks(),
		"nodes":           nodes,
		"edges":           edges,
		"constraints":     constraints,
		"approval_states": approvals,
	})
}

func activityPageLimit(raw string) int {
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 50
	}
	if n > 200 {
		return 200
	}
	return n
}

func (a *aegissAPI) listWorkerHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	exp, err := a.store.GetExploration(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if exp == nil {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	q := r.URL.Query()
	before := int64(0)
	if raw := q.Get("before"); raw != "" {
		before, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || before < 0 {
			aegissError(w, http.StatusBadRequest, "invalid_cursor")
			return
		}
	}
	query := q.Get("q")
	if utf8.RuneCountInString(query) > 200 {
		aegissError(w, http.StatusBadRequest, "query_too_long")
		return
	}
	scope, ok := db.NormalizeWorkerHistoryScope(q.Get("scope"))
	if !ok {
		aegissError(w, http.StatusBadRequest, "invalid_scope")
		return
	}
	items, more, err := a.store.ExplorationGraph(id).WorkerHistory(r.Context(), db.WorkerHistoryFilter{
		Before: before,
		Query:  query,
		Limit:  activityPageLimit(q.Get("limit")),
		Scope:  scope,
	})
	if errors.Is(err, db.ErrInvalidWorkerHistoryScope) {
		aegissError(w, http.StatusBadRequest, "invalid_scope")
		return
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items, "has_more": more})
}

func (a *aegissAPI) listExplorationActivities(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	q := r.URL.Query()
	if q.Has("before") {
		before, err := strconv.ParseInt(q.Get("before"), 10, 64)
		if err != nil || before < 0 {
			aegissError(w, http.StatusBadRequest, "invalid_cursor")
			return
		}
		query := q.Get("q")
		if utf8.RuneCountInString(query) > 200 {
			aegissError(w, http.StatusBadRequest, "query_too_long")
			return
		}
		items, more, err := a.store.ExplorationGraph(id).ActivityPage(r.Context(), db.ActivityPageFilter{
			Session: q.Get("session"),
			Before:  before,
			Limit:   activityPageLimit(q.Get("limit")),
			Query:   query,
		})
		if errors.Is(err, db.ErrInvalidActivitySession) {
			aegissError(w, http.StatusBadRequest, "invalid_session")
			return
		}
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, http.StatusOK, map[string]any{"items": items, "has_more": more})
		return
	}
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	items, err := a.store.ExplorationGraph(id).ListActivities(r.Context(), after, 300)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (a *aegissAPI) getExplorationActivitySummary(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	summary, err := a.store.ExplorationGraph(id).ActivitySummary(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, summary)
}

func (a *aegissAPI) streamExplorationEvents(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		aegissError(w, http.StatusInternalServerError, "streaming_unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsub := a.broadcaster.Subscribe(expStreamKey(id))
	defer unsub()
	statusCh, unsubStatus := a.broadcaster.SubscribeStatus(expStreamKey(id))
	defer unsubStatus()

	cursor, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	after := cursor
	sendStatus := func(st StreamStatus) {
		writeSSE(w, flusher, "status", map[string]any{
			"status": st.Status, "summary": st.Summary,
			"running": a.live.IsMainAgentRunning(id), "planner_phase": a.live.PlannerPhase(id),
		})
	}
	sendStatus(StreamStatus{})
	if defaults := a.live.sessionModelDefaults(r.Context()); defaults != nil {
		writeSSE(w, flusher, "model_defaults", defaults)
	}
	for {
		hist, err := a.store.ExplorationGraph(id).ListActivities(r.Context(), after, 500)
		if err != nil {
			return
		}
		for _, item := range hist {
			if item.ID > after {
				after = item.ID
			}
			writeSSE(w, flusher, "activity", item)
		}
		if len(hist) < 500 {
			break
		}
	}
	flusher.Flush()

	keepAlive := time.NewTicker(20 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case st, open := <-statusCh:
			if !open {
				return
			}
			sendStatus(st)
		case item, open := <-ch:
			if !open {
				return
			}
			if item.Kind == "pause_report_changed" && item.ID == 0 {
				writeSSE(w, flusher, "pause_report_changed", map[string]int64{"exploration_id": id})
				continue
			}
			// Parallel workers can publish in a different order than their
			// inserts. The client keeps the latest model activity per session.
			if item.NoticeVersion == 0 && (item.ID <= cursor || (item.ID <= after && item.Kind != "model")) {
				continue
			}
			after = max(after, item.ID)
			writeSSE(w, flusher, "activity", item)
		}
	}
}

func (a *aegissAPI) pauseExploration(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	if err := a.live.Pause(id); err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]string{"status": "paused"})
}

func (a *aegissAPI) resumeExploration(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	exp, err := a.store.GetExploration(r.Context(), id)
	if err != nil || exp == nil {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	if err := a.live.Resume(id); err != nil {
		aegissStoreError(w, err)
		return
	}
	a.live.StartResumed(a.appCtx, exp)
	aegissJSON(w, http.StatusOK, map[string]string{"status": "open"})
}

func (a *aegissAPI) cancelExploration(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	if err := a.live.Cancel(id, agentrt.AbortUserCancel); err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

func (a *aegissAPI) restartExploration(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	exp, err := a.live.Restart(r.Context(), a.appCtx, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]string{"status": exp.Status})
}

func (a *aegissAPI) steerExplorationIntent(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	intentID, ok := aegissID(w, r, "intent")
	if !ok {
		return
	}
	var req struct {
		Message string `json:"message"`
	}
	if !aegissDecode(w, r, &req) || strings.TrimSpace(req.Message) == "" {
		aegissError(w, http.StatusBadRequest, "message_required")
		return
	}
	if err := a.live.SteerIntent(id, intentID, req.Message); err != nil {
		aegissError(w, http.StatusConflict, err.Error())
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"steered": intentID})
}

func (a *aegissAPI) killExplorationIntent(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	intentID, ok := aegissID(w, r, "intent")
	if !ok {
		return
	}
	if err := a.live.KillIntent(id, intentID); err != nil {
		aegissError(w, http.StatusConflict, err.Error())
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"killed": intentID})
}

func (a *aegissAPI) pauseExplorationIntent(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	intentID, ok := aegissID(w, r, "intent")
	if !ok {
		return
	}
	if err := a.live.PauseIntent(r.Context(), id, intentID); err != nil {
		aegissError(w, http.StatusConflict, err.Error())
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"paused": intentID})
}

func (a *aegissAPI) resumeExplorationIntent(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	intentID, ok := aegissID(w, r, "intent")
	if !ok {
		return
	}
	if err := a.live.ResumeIntent(r.Context(), id, intentID); err != nil {
		aegissError(w, http.StatusConflict, err.Error())
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"resumed": intentID})
}

func (a *aegissAPI) rerunExplorationIntent(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	intentID, ok := aegissID(w, r, "intent")
	if !ok {
		return
	}
	if err := a.live.RerunIntent(r.Context(), id, intentID); err != nil {
		aegissError(w, http.StatusConflict, err.Error())
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"requeued": intentID})
}

func (a *aegissAPI) rerunBlockedExplorationIntents(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	n, err := a.live.RerunBlockedIntents(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"requeued": n})
}

func (a *aegissAPI) chatExplorationMain(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	exp, err := a.store.GetExploration(r.Context(), id)
	if err != nil || exp == nil {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	var req struct {
		Message string `json:"message"`
	}
	if !aegissDecode(w, r, &req) || strings.TrimSpace(req.Message) == "" {
		aegissError(w, http.StatusBadRequest, "message_required")
		return
	}
	if a.live.IsMainAgentRunning(id) {
		aegissError(w, http.StatusConflict, "main_agent_busy")
		return
	}
	res, ok := a.live.resolveTaskLLM(r.Context(), "main")
	if !ok || res.Provider == nil {
		aegissError(w, http.StatusServiceUnavailable, "no_llm_configured")
		return
	}
	outputLocale := requestLocale(r)
	if outputLocale == "" {
		outputLocale = exp.OutputLocale
	}
	ma := agentrt.NewMainAgent(agentrt.MainAgentConfig{
		CurrentEngine:  a.live.engine.Load,
		KnowledgeIndex: a.engine.KnowledgeIndex(exp.ProjectID),
		Store:          a.store,
		Sandbox:        a.engine.Sandbox,
		Provider:       res.Provider,
		Model:          res.Model,
		OutputLocale:   outputLocale,
		DataDir:        a.dataDir,
		Transcripts:    a.live.Transcripts(),
		WindowTokens:   res.WindowTokens,
		MaxTurns:       envIntOr("AEGISS_MAIN_MAX_TURNS", 12),
		NonStreaming:   func() bool { return !res.Streaming },
		NoaEnabled:     noaEnabled,
		MaxTokens:      func() int { return res.MaxTokens },
		Hooks:          guard.New(a.live.coordinator, nil),
		NotifyWake:     func() { a.live.Wake(id, agentrt.TriggerEvent{Kind: "hint", Detail: "MainAgent updated exploration"}) },
		ControlTools:   a.mainControlTools(id),
	})
	started := a.live.StartMainAgentTurn(a.appCtx, id, func(runCtx context.Context) {
		a.broadcaster.PublishStatus(expStreamKey(id), StreamStatus{Status: exp.Status, Running: true})
		a.live.emitExpActivity(runCtx, id, db.Activity{Worker: "human", Kind: "user", Summary: req.Message, Detail: req.Message})
		mCtx := llmrec.WithAttribution(
			intercept.WithContextInfo(a.live.wrapSideCtx(runCtx), intercept.ContextInfo{
				ProjectID:     exp.ProjectID,
				ExplorationID: id,
				Worker:        "mainagent",
				EmitActivity: func(act db.Activity) {
					a.live.emitExpActivity(context.Background(), id, act)
				},
			}),
			llmrec.Attribution{ProjectID: exp.ProjectID, Worker: "mainagent"},
		)
		_, chatErr := ma.Chat(mCtx, exp, req.Message, func(act db.Activity) {
			a.live.emitExpActivity(context.Background(), id, act)
		})
		if chatErr != nil && runCtx.Err() == nil {
			a.live.emitExpActivity(context.Background(), id, db.Activity{
				Worker:  "mainagent",
				Kind:    "error",
				IsError: true,
				Summary: chatErr.Error(),
				Detail:  chatErr.Error(),
			})
		}
	})
	if !started {
		aegissError(w, http.StatusConflict, "main_agent_busy")
		return
	}
	aegissJSON(w, http.StatusAccepted, map[string]any{"status": "running", "exploration_id": id})
}

func (a *aegissAPI) stopExplorationMain(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	stopped := a.live.StopMainAgent(id)
	aegissJSON(w, http.StatusOK, map[string]any{"stopped": stopped, "exploration_id": id})
}

func (a *aegissAPI) explorationSideParent(id, intentID int64, role string) sidequestion.Parent {
	if intentID > 0 {
		return sidequestion.Parent{TaskID: id, ExplorationID: id, IntentID: intentID}
	}
	role = strings.TrimSpace(role)
	if role == "" {
		role = "planner"
	}
	return sidequestion.Parent{TaskID: id, ExplorationID: id, Role: role}
}

func (a *aegissAPI) listExplorationSideQuestions(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	q := r.URL.Query()
	target := sideTarget{Role: q.Get("role")}
	for field, dest := range map[string]*int64{"intent_id": &target.IntentID, "attempt_id": &target.AttemptID, "revision": &target.Revision} {
		if q.Has(field) {
			n, err := strconv.ParseInt(q.Get(field), 10, 64)
			if err != nil || n < 0 {
				aegissError(w, 400, "invalid_side_target")
				return
			}
			*dest = n
		}
	}
	scope, ok := a.sideScope(w, r, id, target)
	if !ok {
		return
	}
	a.listSideQuestions(w, r, scope)
}

func (a *aegissAPI) listSideQuestions(w http.ResponseWriter, r *http.Request, scope db.SideScope) {
	w.Header().Set("Cache-Control", "no-store")
	p := scope.Parent
	attempts, err := a.store.SideAttempts(r.Context(), scope)
	if err != nil {
		sideError(w, err)
		return
	}
	archives, err := a.store.SideArchives(r.Context(), scope)
	if err != nil {
		sideError(w, err)
		return
	}
	archived := r.URL.Query().Has("archive")
	if archived {
		rev, err := strconv.ParseInt(r.URL.Query().Get("archive"), 10, 64)
		if err != nil || !slices.Contains(archives, rev) {
			aegissError(w, 404, "side_archive_not_found")
			return
		}
		p.Revision, p.AttemptID = rev, 0
	}
	var updates <-chan sidequestion.Exchange
	flusher, canStream := w.(http.Flusher)
	if canStream && strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		var unsubscribe func()
		updates, unsubscribe = a.broadcaster.SubscribeSide(p.Key())
		defer unsubscribe()
	}
	items, err := a.store.ListSideRequests(r.Context(), p.Key(), 50)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	// Side questions use the default pool independently of the parent role.
	engine := a.live.engine.Load()
	model := engine.PreferredModel(engine.ResolveAllPlanningModels(r.Context()), db.AgentRole{})
	snapshot := map[string]any{"items": items, "default_model": model, "scope": scope, "attempts": attempts, "archives": archives, "archived": archived}
	if updates == nil {
		aegissJSON(w, http.StatusOK, snapshot)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	writeSSE(w, flusher, "snapshot", snapshot)
	keepAlive := time.NewTicker(20 * time.Second)
	defer keepAlive.Stop()
	var lastID, lastModel, lastAnswer string
	var lastSeq int64
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case update, open := <-updates:
			if !open {
				return
			}
			if update.ID == lastID && update.Sequence <= lastSeq && update.Answer == lastAnswer && update.Context.AnswerModel == lastModel {
				continue
			}
			lastID, lastModel, lastAnswer, lastSeq = update.ID, update.Context.AnswerModel, update.Answer, update.Sequence
			writeSSE(w, flusher, "exchange", update)
		}
	}
}

func (a *aegissAPI) askExplorationSideQuestion(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		sideTarget
		agentrt.SideOptions
		ClientID string `json:"client_request_id"`
		Question string `json:"question"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Question) == "" {
		aegissError(w, http.StatusBadRequest, "question_required")
		return
	}
	scope, ok := a.sideScope(w, r, id, req.sideTarget)
	if !ok {
		return
	}
	p := scope.Parent
	if err := req.Validate(p); err != nil {
		sideError(w, err)
		return
	}
	if req.ClientID == "" {
		req.ClientID = fmt.Sprintf("sq-%d", time.Now().UnixNano())
	}
	res, ok := a.live.resolveLLM(r.Context(), nil, db.AgentRole{Key: "worker", Kind: "worker"})
	if !ok || res.Provider == nil {
		aegissError(w, http.StatusServiceUnavailable, "no_llm_configured")
		return
	}
	locale := requestLocale(r)
	if locale == "" {
		if exp, gerr := a.store.GetExploration(r.Context(), id); gerr == nil && exp != nil {
			locale = exp.OutputLocale
		}
	}

	runner := agentrt.NewSideQuestionRunner(a.store, res.Provider, sidequestion.Model{
		Name: res.Model, Model: res.Model, Streaming: res.Streaming, WindowTokens: res.WindowTokens,
	})
	ctx, finish := a.live.sideTurn(r.Context(), p)
	defer finish()
	ex, err := runner.AskScoped(ctx, p, req.ClientID, req.Question, locale, req.SideOptions, func(update sidequestion.Exchange) {
		a.broadcaster.PublishSide(p.Key(), update)
	})
	if err != nil {
		if ex == nil {
			sideError(w, err)
		} else {
			aegissError(w, http.StatusBadGateway, ex.Error)
		}
		return
	}
	aegissJSON(w, http.StatusOK, ex)
}

func (a *aegissAPI) streamGlobalEvents(w http.ResponseWriter, r *http.Request) {
	project := queryProjectID(r)
	globalApprovals := r.URL.Query().Get("global_approvals") == "1"
	if project == 0 && r.URL.Query().Has("project_id") {
		aegissError(w, 400, "invalid_project")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		aegissError(w, http.StatusInternalServerError, "streaming_unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	writeSSE(w, flusher, "ready", map[string]bool{"ok": true})

	ch, unsub := a.broadcaster.SubscribeGlobal()
	defer unsub()
	keepAlive := time.NewTicker(20 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			// Deleted rows are no longer available to DomainEventVisible.
			if ev.ProjectID != 0 {
				if project == 0 || project == ev.ProjectID {
					writeSSE(w, flusher, ev.Type, ev)
				} else if globalApprovals {
					writeSSE(w, flusher, "approval.changed", struct{}{})
				}
				continue
			}
			if project > 0 && !a.store.DomainEventVisible(r.Context(), project, ev.ExplorationID, ev.ConversationID) {
				// Refresh the global queue and badge without sharing a foreign task's details.
				if globalApprovals && strings.HasPrefix(ev.Type, "approval.") {
					writeSSE(w, flusher, "approval.changed", struct{}{})
				}
				continue
			}
			writeSSE(w, flusher, ev.Type, ev)
		}
	}
}

func (a *aegissAPI) getServerLogs(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": appLogSink.Recent(limit)})
}

func (a *aegissAPI) streamServerLogs(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		aegissError(w, http.StatusInternalServerError, "streaming_unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsub := appLogSink.Subscribe()
	defer unsub()
	for _, ll := range appLogSink.Recent(100) {
		writeSSE(w, flusher, "log", ll)
	}
	keepAlive := time.NewTicker(20 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ll, open := <-ch:
			if !open {
				return
			}
			writeSSE(w, flusher, "log", ll)
		}
	}
}
