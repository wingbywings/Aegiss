package runtimeapi

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/capability"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func (a *aegissAPI) agentRoles(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodGet {
		items, err := a.store.ListAgentRoles(ctx, project)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		roles := make([]db.AgentRole, 0, len(items))
		for _, role := range items {
			role.Tools = slices.DeleteFunc(role.Tools, func(name string) bool { return !capability.AgentToolAllowed(role.Kind, name) })
			roles = append(roles, role)
		}
		chatKeys, err := a.store.ChatAgentKeys(ctx, project)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, http.StatusOK, map[string]any{"items": roles, "chat_keys": chatKeys, "catalog": capability.AgentCatalog(), "allowed": capability.AllowedAgentTools(), "available": capability.AllAgentTools()})
		return
	}
	var item db.AgentRole
	if !aegissDecode(w, r, &item) {
		return
	}
	item.Label = strings.TrimSpace(item.Label)
	if !capability.ValidAgentTools(item.Kind, item.Tools) || !taskplan.ValidRoleKey(item.Key) || !boundedText(item.Label, 160) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_agent_role")
		return
	}
	expected := 0
	status := http.StatusCreated
	if r.Method == http.MethodPut {
		expected, ok = aegissExpected(w, r)
		if !ok {
			return
		}
		status = http.StatusOK
	}
	result, err := a.store.SaveAgentRole(ctx, project, item, expected)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, status, result.Version, result)
}

func (a *aegissAPI) runAgents(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	items, err := a.store.ListAgentSessions(r.Context(), project, run, after, aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, items, func(item db.AgentSession) int64 { return item.ID })
}

func (a *aegissAPI) agentMessages(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	session, ok := aegissID(w, r, "session")
	if !ok {
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodGet {
		after, ok := aegissCursor(w, r)
		if !ok {
			return
		}
		items, err := a.store.ListAgentMessages(ctx, project, run, session, after, aegissPageSize+1)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissPage(w, items, func(item db.AgentMessage) int64 { return item.ID })
		return
	}
	if r.PathValue("message") != "" {
		id, ok := aegissID(w, r, "message")
		if !ok {
			return
		}
		item, err := a.store.AckAgentMessage(ctx, project, run, session, id)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, http.StatusOK, item)
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	var input struct {
		Body          string `json:"body"`
		Attachment    int64  `json:"attachment_id,string,omitempty"`
		ReplyRevision *int64 `json:"reply_revision,omitempty"`
		TTL           int    `json:"ttl_seconds,omitempty"`
	}
	if !aegissDecode(w, r, &input) {
		return
	}
	if input.TTL == 0 {
		input.TTL = 3600
	}
	if !boundedText(strings.TrimSpace(input.Body), 3000) || input.TTL < 5 || input.TTL > 86400 {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_agent_message")
		return
	}
	if input.Attachment != 0 {
		if _, _, err := a.store.GetProjectUpload(ctx, project, input.Attachment); err != nil {
			aegissStoreError(w, err)
			return
		}
	}
	body, err := a.store.RedactProjectText(ctx, a.vault, project, input.Body)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	item, err := a.store.SendOwnerAgentMessage(ctx, project, run, session, key, body, time.Duration(input.TTL)*time.Second, input.Attachment, input.ReplyRevision)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusCreated, item)
}

func (a *aegissAPI) agentTrace(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	exclude, err := strconv.ParseInt(query.Get("exclude_session"), 10, 64)
	if err != nil || exclude <= 0 || len(query.Get("q")) > 120 {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_trace_scope")
		return
	}
	items, err := a.store.SearchAgentTrace(r.Context(), project, run, exclude, after, query.Get("q"), aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, items, func(item db.AgentTrace) int64 { return item.ID })
}

func (a *aegissAPI) modelCalls(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	items, err := a.store.ListModelCalls(r.Context(), project, run)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	wait, err := a.store.GetRunWait(r.Context(), project, run)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items, "wait": wait})
}

func (a *aegissAPI) validateTaskContext(w http.ResponseWriter, r *http.Request, project int64, def taskplan.Definition) bool {
	if err := taskplan.ValidateDelegation(def); err != nil {
		aegissJSON(w, http.StatusUnprocessableEntity, map[string]string{"code": "invalid_delegation", "message": err.Error()})
		return false
	}
	if len(def.ContextEntities) > 8 {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_context_versions")
		return false
	}
	for _, raw := range def.ContextEntities {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			aegissError(w, http.StatusUnprocessableEntity, "invalid_context_versions")
			return false
		}
		item, err := a.store.GetEntity(r.Context(), project, id)
		if err != nil {
			aegissStoreError(w, err)
			return false
		}
		if len(item.Evidence) > 12000 {
			aegissError(w, http.StatusUnprocessableEntity, "context_version_too_large")
			return false
		}
	}
	if def.PlannerRole == "" && len(def.Delegations) == 0 {
		return true
	}
	roles, err := a.store.ListAgentRoles(r.Context(), project)
	if err != nil {
		aegissStoreError(w, err)
		return false
	}
	index := map[string]string{}
	for _, role := range roles {
		index[role.Key] = role.Kind
	}
	var verify func([]taskplan.Subgoal) error
	verify = func(items []taskplan.Subgoal) error {
		for _, item := range items {
			if item.Role != "" && index[item.Role] != "subplanner" {
				return fmt.Errorf("subgoal %q needs a project Subplanner role", item.Key)
			}
			if err := verify(item.Children); err != nil {
				return err
			}
		}
		return nil
	}
	if def.PlannerRole != "" && index[def.PlannerRole] != "planner" {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_planner_role")
		return false
	}
	if err := verify(def.Delegations); err != nil {
		aegissJSON(w, http.StatusUnprocessableEntity, map[string]string{"code": "invalid_subplanner_role", "message": err.Error()})
		return false
	}
	return true
}

func (a *aegissAPI) agentTools(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := a.store.GetProject(ctx, project); err != nil {
		aegissStoreError(w, err)
		return
	}
	if r.Method == http.MethodPut {
		rev, ok := aegissExpected(w, r)
		if !ok {
			return
		}
		var settings db.ToolSettings
		if !aegissDecode(w, r, &settings) {
			return
		}
		if !settings.Valid() || !execution.ValidToolParameters(settings) {
			aegissError(w, 422, "invalid_agent_tool")
			return
		}
		if err := a.store.SaveProjectTools(ctx, project, rev, settings); err != nil {
			aegissStoreError(w, err)
			return
		}
	}
	settings, rev, err := a.store.ProjectTools(ctx, project)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, 200, rev, map[string]any{"revision": rev, "settings": settings, "catalog": capability.AgentCatalog(), "allowed": capability.AllowedAgentTools(), "available": capability.AllAgentTools(), "parameters": execution.ToolParameters()})
}

func (a *aegissAPI) roleModels(w http.ResponseWriter, r *http.Request) {
	var items []db.RoleModel
	var err error
	if r.Method == http.MethodGet {
		items, err = a.store.ListRoleModels(r.Context())
	} else {
		var req struct {
			Items []db.RoleModel `json:"items"`
		}
		if !aegissDecode(w, r, &req) {
			return
		}
		items, err = a.store.SaveRoleModels(r.Context(), req.Items)
	}
	if errors.Is(err, db.ErrInvalidRoleModel) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_role_model")
		return
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items})
}
