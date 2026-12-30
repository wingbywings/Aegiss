package runtimeapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/guard"
	"github.com/wingbywings/Aegiss/internal/intercept"
	"github.com/wingbywings/Aegiss/llmrec"
	"github.com/wingbywings/Aegiss/sidequestion"
)

func (a *aegissAPI) registerConversations(mux *http.ServeMux) {
	for _, pattern := range []string{
		"GET /api/v1/projects/{project}/chat-agents",
		"POST /api/v1/projects/{project}/chat-agents",
		"PUT /api/v1/projects/{project}/chat-agents/{key}",
		"DELETE /api/v1/projects/{project}/chat-agents/{key}",
	} {
		mux.HandleFunc(pattern, a.auth(a.chatAgents))
	}
	mux.HandleFunc("GET /api/v1/conversations", a.auth(a.listConversations))
	mux.HandleFunc("POST /api/v1/conversations", a.auth(a.withWorkspace(a.createConversation)))
	mux.HandleFunc("GET /api/v1/conversations/{id}", a.auth(a.getConversation))
	mux.HandleFunc("PATCH /api/v1/conversations/{id}", a.auth(a.patchConversation))
	mux.HandleFunc("DELETE /api/v1/conversations/{id}", a.auth(a.withWorkspace(a.deleteConversation)))
	mux.HandleFunc("GET /api/v1/conversations/{id}/activities", a.auth(a.listConvActivities))
	mux.HandleFunc("POST /api/v1/conversations/{id}/messages", a.auth(a.withWorkspace(a.sendConvMessage)))
	mux.HandleFunc("POST /api/v1/conversations/{id}/stop", a.auth(a.stopConvTurn))
	mux.HandleFunc("GET /api/v1/conversations/{id}/events", a.auth(a.streamConvEvents))
	mux.HandleFunc("GET /api/v1/conversations/{id}/side-questions", a.auth(a.listConvSideQuestions))
	mux.HandleFunc("POST /api/v1/conversations/{id}/side-questions", a.auth(a.askConvSideQuestion))
}

func (a *aegissAPI) listConversations(w http.ResponseWriter, r *http.Request) {
	items, err := a.store.ListConversations(r.Context(), queryProjectID(r))
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if a.live != nil {
		for i := range items {
			if items[i].Conversation != nil {
				items[i].Running = a.live.IsConversationRunning(items[i].ID)
			}
		}
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (a *aegissAPI) createConversation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID *int64 `json:"project_id"`
		AgentKey  string `json:"agent_key"`
		Title     string `json:"title"`
		db.ConversationModel
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.InstanceModelID != "" || req.LLMProfileID != nil {
		available := false
		for _, m := range a.engine.ResolveAllPlanningModels(r.Context()) {
			if (req.InstanceModelID != "" && m.InstanceModelID == req.InstanceModelID) ||
				(req.LLMProfileID != nil && m.ProfileID > 0 && m.ProfileID == *req.LLMProfileID) {
				available = true
				break
			}
		}
		if !available {
			aegissError(w, http.StatusBadRequest, "chat_model_unavailable")
			return
		}
	}
	c, err := a.store.CreateConversationWithModel(r.Context(), req.ProjectID, req.AgentKey, req.Title, req.ConversationModel)
	if err != nil {
		aegissError(w, http.StatusBadRequest, err.Error())
		return
	}
	aegissJSON(w, http.StatusCreated, c)
}

func (a *aegissAPI) getConversation(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	c, err := a.store.GetConversation(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if c == nil {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"id":                c.ID,
		"project_id":        c.ProjectID,
		"agent_key":         c.AgentKey,
		"agent_kind":        c.AgentKind,
		"agent_name":        c.AgentName,
		"title":             c.Title,
		"llm_profile_id":    c.LLMProfileID,
		"instance_model_id": c.InstanceModelID,
		"sandbox_scope":     c.SandboxScope,
		"sandbox_owner_id":  c.SandboxOwnerID,
		"pinned":            c.Pinned,
		"pinned_at":         c.PinnedAt,
		"created_at":        c.CreatedAt,
		"updated_at":        c.UpdatedAt,
		"running":           a.live.IsConversationRunning(id),
	})
}

func (a *aegissAPI) patchConversation(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Title  *string `json:"title"`
		Pinned *bool   `json:"pinned"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Title != nil {
		_ = a.store.UpdateConversationTitle(r.Context(), id, *req.Title)
	}
	if req.Pinned != nil {
		_ = a.store.SetConversationPin(r.Context(), id, *req.Pinned)
	}
	c, _ := a.store.GetConversation(r.Context(), id)
	aegissJSON(w, http.StatusOK, c)
}

func (a *aegissAPI) deleteConversation(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	if err := a.store.DeleteConversation(r.Context(), id); err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (a *aegissAPI) listConvActivities(w http.ResponseWriter, r *http.Request) {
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
		items, more, err := a.store.ConvActivityPage(r.Context(), id, before, activityPageLimit(q.Get("limit")))
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		resp := map[string]any{"items": items, "has_more": more}
		if before == 0 {
			todos, err := a.store.ConvLatestTodos(r.Context(), id)
			if err != nil {
				aegissStoreError(w, err)
				return
			}
			resp["todos"] = todos
		}
		aegissJSON(w, http.StatusOK, resp)
		return
	}
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	items, err := a.store.ListConvActivities(r.Context(), id, after, 300)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (a *aegissAPI) emitConvActivity(ctx context.Context, convID int64, act db.Activity) {
	if err := a.store.AppendConvActivity(ctx, convID, &act); err != nil {
		return
	}
	a.broadcaster.Publish(convStreamKey(convID), act)
}

func (a *aegissAPI) sendConvMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	c, err := a.store.GetConversation(r.Context(), id)
	if err != nil || c == nil {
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

	if a.live.IsConversationRunning(id) {
		aegissError(w, http.StatusConflict, "conversation_busy")
		return
	}

	var projID int64
	if c.ProjectID != nil {
		projID = *c.ProjectID
	}
	res, ok := a.live.resolveLLM(r.Context(), c, db.AgentRole{})
	if !ok || res.Provider == nil {
		aegissError(w, http.StatusServiceUnavailable, "no_llm_configured")
		return
	}

	locale := requestLocale(r)

	a.emitConvActivity(r.Context(), id, db.Activity{
		Worker: "human", Kind: "user", Summary: req.Message, Detail: req.Message,
	})

	if c.Title == "" || c.Title == "New conversation" {
		go func(msg string) {
			tctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			title := agentrt.GenerateAutoTitleForLocale(tctx, res.Provider, res.Model, msg, locale)
			if title != "" {
				_ = a.store.UpdateConversationTitle(tctx, id, title)
			}
		}(req.Message)
	}

	cfg := agentrt.ChatConfig{
		CurrentEngine:  a.live.engine.Load,
		KnowledgeIndex: a.engine.KnowledgeIndex(projID),
		Store:          a.store,
		Sandbox:        a.engine.Sandbox,
		Provider:       res.Provider,
		Model:          res.Model,
		OutputLocale:   locale,
		DataDir:        a.dataDir,
		Transcripts:    a.live.Transcripts(),
		WindowTokens:   res.WindowTokens,
		NonStreaming:   func() bool { return !res.Streaming },
		NoaEnabled:     noaEnabled,
		MaxTokens:      func() int { return res.MaxTokens },
		Hooks:          guard.New(a.live.coordinator, nil),
	}
	switch c.AgentKind {
	case "auto":
		if c.AgentKey == "auto" && projID > 0 {
			cfg.SystemPrompt = expertPrompt
			cfg.ExtraTools = a.expertTools(projID, id)
		}
	case "custom":
		cfg.SystemPrompt = c.AgentPrompt
	}
	chat := agentrt.NewChatAgent(cfg)
	started := a.live.StartConversationTurn(a.appCtx, id, func(runCtx context.Context) {
		a.broadcaster.PublishStatus(convStreamKey(id), StreamStatus{Status: "running", Running: true})
		a.broadcaster.PublishGlobal(GlobalEvent{ProjectID: projID, Type: "conversation_status", ConversationID: id, Status: "running"})
		defer func() {
			a.broadcaster.PublishStatus(convStreamKey(id), StreamStatus{Status: "idle", Running: false})
			a.broadcaster.PublishGlobal(GlobalEvent{ProjectID: projID, Type: "conversation_status", ConversationID: id, Status: "idle"})
		}()

		cCtx := agentrt.WithRequestLocale(
			llmrec.WithAttribution(
				intercept.WithContextInfo(a.live.wrapSideCtx(runCtx), intercept.ContextInfo{
					ProjectID:      projID,
					ConversationID: id,
					Worker:         c.AgentKey,
					EmitActivity: func(act db.Activity) {
						a.emitConvActivity(context.Background(), id, act)
					},
				}),
				llmrec.Attribution{ProjectID: projID, Worker: "chat"},
			),
			locale,
		)
		_, chatErr := chat.Chat(cCtx, projID, id, c.AgentKey, req.Message, 24, 10*time.Minute, func(act db.Activity) {
			a.emitConvActivity(context.Background(), id, act)
		})
		if chatErr != nil && runCtx.Err() == nil {
			a.emitConvActivity(context.Background(), id, db.Activity{
				Worker:  c.AgentKey,
				Kind:    "error",
				IsError: true,
				Summary: chatErr.Error(),
				Detail:  chatErr.Error(),
			})
		}
	})
	if !started {
		aegissError(w, http.StatusConflict, "conversation_busy")
		return
	}
	aegissJSON(w, http.StatusAccepted, map[string]any{"status": "running", "conversation_id": id})
}

func (a *aegissAPI) stopConvTurn(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	stopped := a.live.StopConversation(id)
	aegissJSON(w, http.StatusOK, map[string]any{"stopped": stopped, "conversation_id": id})
}

func (a *aegissAPI) streamConvEvents(w http.ResponseWriter, r *http.Request) {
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

	ch, unsub := a.broadcaster.Subscribe(convStreamKey(id))
	defer unsub()
	statusCh, unsubStatus := a.broadcaster.SubscribeStatus(convStreamKey(id))
	defer unsubStatus()

	running := a.live.IsConversationRunning(id)
	st := "idle"
	if running {
		st = "running"
	}
	writeSSE(w, flusher, "status", StreamStatus{Status: st, Running: running})
	sendApprovals := func() {
		if states, err := a.store.ConversationApprovalStates(r.Context(), id); err == nil {
			writeSSE(w, flusher, "approval_states", states)
		}
	}
	sendApprovals()

	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	for {
		hist, err := a.store.ListConvActivities(r.Context(), id, after, 500)
		if err != nil {
			break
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
		case s, open := <-statusCh:
			if !open {
				return
			}
			if strings.HasPrefix(s.Status, "approval.") {
				sendApprovals()
			}
			writeSSE(w, flusher, "status", s)
		case item, open := <-ch:
			if !open {
				return
			}
			if item.ID <= after {
				continue
			}
			after = item.ID
			writeSSE(w, flusher, "activity", item)
		}
	}
}

func (a *aegissAPI) listConvSideQuestions(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	scope, err := a.store.ResolveSideScope(r.Context(), sidequestion.Parent{ConversationID: id})
	if err != nil {
		sideError(w, err)
		return
	}
	a.listSideQuestions(w, r, scope)
}

func (a *aegissAPI) askConvSideQuestion(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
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
	if req.ClientID == "" {
		req.ClientID = fmt.Sprintf("sq-%d", time.Now().UnixNano())
	}
	res, ok := a.live.resolveLLM(r.Context(), nil, db.AgentRole{})
	if !ok || res.Provider == nil {
		aegissError(w, http.StatusServiceUnavailable, "no_llm_configured")
		return
	}
	locale := requestLocale(r)
	p := sidequestion.Parent{ConversationID: id}
	runner := agentrt.NewSideQuestionRunner(a.store, res.Provider, sidequestion.Model{Name: res.Model, Model: res.Model, Streaming: res.Streaming, WindowTokens: res.WindowTokens})
	ctx, finish := a.live.sideTurn(r.Context(), p)
	defer finish()
	ex, err := runner.AskWithLocale(ctx, p, req.ClientID, req.Question, locale, func(update sidequestion.Exchange) {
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
