package runtimeapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/execution"
)

var errWorkbenchModel = errors.New("workbench model unavailable")

func (a *aegissAPI) chatReply(ctx context.Context, project int64, instructions string, payload []byte, max int, provider llm.Provider, role db.AgentRole, shared map[string]string) (string, error) {
	if provider == nil {
		return "", errWorkbenchModel
	}
	redact, err := a.store.ProjectTextRedactor(ctx, a.vault, project)
	if err != nil {
		return "", err
	}
	payload, err = credential.RedactJSONStrings(payload, redact)
	if err != nil {
		return "", err
	}
	request := llm.CompletionRequest{
		System: []string{instructions}, Messages: []llm.Message{llm.UserText(string(payload))}, MaxTokens: max,
	}
	ctx, cancel := context.WithTimeout(ctx, a.engine.ModelCallTimeout())
	defer cancel()
	for name, data := range shared {
		shared[name] = redact(data)
	}
	reply, err := execution.Discuss(ctx, provider, role, request, shared)
	if err != nil {
		return "", errWorkbenchModel
	}
	return redact(reply), nil
}

func (a *aegissAPI) projectChat(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		history, err := a.store.ProjectDiscussion(r.Context(), project)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, 200, history)
		return
	}
	if r.Method == http.MethodDelete {
		if err := a.store.UpdateDiscussion(r.Context(), project, nil); err != nil {
			aegissStoreError(w, err)
			return
		}
		w.WriteHeader(204)
		return
	}
	var input struct {
		Inputs         []string `json:"input_versions,omitempty"`
		Allow          bool     `json:"allow_model_read,omitempty"`
		Thread         string   `json:"thread,omitempty"`
		SessionContext string   `json:"session_context,omitempty"`
		Agent          string   `json:"agent,omitempty"`
		Model          string   `json:"model,omitempty"`
		Remember       bool     `json:"remember,omitempty"`
		Messages       []struct {
			Role string `json:"role"`
			Text string `json:"text"`
		} `json:"messages"`
	}
	if !aegissDecode(w, r, &input) {
		return
	}
	if len(input.Messages) == 0 || len(input.Messages) > 12 || input.Messages[len(input.Messages)-1].Role != "user" {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_chat")
		return
	}
	for _, m := range input.Messages {
		if !boundedText(m.Text, 8000) || (m.Role != "user" && m.Role != "assistant") {
			aegissError(w, http.StatusUnprocessableEntity, "invalid_chat")
			return
		}
	}
	current, err := a.store.GetProject(r.Context(), project)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	defaultProvider, _, configured := a.engine.DefaultPlannerProvider(r.Context())
	if !configured {
		aegissJSON(w, http.StatusOK, map[string]any{"project": current.Name, "model_configured": false})
		return
	}
	if len(input.Inputs) > 4 || (len(input.Inputs) > 0 && !input.Allow) {
		aegissError(w, 422, "invalid_chat_scope")
		return
	}
	var agent db.AgentRole
	if input.Agent == "" {
		input.Agent = "main"
	}
	{
		roles, err := a.store.ListAgentRoles(r.Context(), project)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		for _, v := range roles {
			if v.Key == input.Agent {
				if len(input.Inputs) > 0 && !v.Allows("read_files") || input.SessionContext != "" && !v.Allows("read_session") {
					aegissError(w, 422, "agent_tool_denied")
					return
				}
				agent = v
				if v.Locked || input.Model == "" {
					input.Model = v.Model
				}
			}
		}
		if agent.Key == "" {
			aegissError(w, 422, "invalid_role")
			return
		}
	}
	excerpts := map[string]string{}
	for _, ref := range input.Inputs {
		id, err := strconv.ParseInt(ref, 10, 64)
		if err != nil || id <= 0 {
			aegissError(w, 422, "invalid_input_versions")
			return
		}
		file, path, err := a.store.GetProjectUpload(r.Context(), project, id)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		data, err := execution.ReadProjectUpload(a.dataDir, project, path, file, 2<<20)
		if err != nil || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
			aegissError(w, 422, "invalid_text_attachment")
			return
		}
		excerpts[ref] = strings.ToValidUTF8(string(data[:min(3000, len(data))]), "")
	}
	var thread int64
	if input.Thread != "" && input.Thread != "new" {
		thread, err = strconv.ParseInt(input.Thread, 10, 64)
		if err != nil || thread <= 0 {
			aegissError(w, 422, "invalid_thread")
			return
		}
		if _, err = a.store.Thread(r.Context(), project, thread, false); err != nil {
			aegissStoreError(w, err)
			return
		}
	}
	provider := defaultProvider
	if input.Model != "" {
		provider = nil
		for _, v := range a.engine.ResolveAllPlanningModels(r.Context()) {
			if v.Name == input.Model {
				provider = v.Provider
			}
		}
		if provider == nil {
			aegissError(w, 422, "invalid_model")
			return
		}
	}
	content := map[string]any{"project": current.Name, "agent": agent.Kind + " · " + agent.Label, "messages": input.Messages}
	shared := map[string]string{}
	if len(excerpts) > 0 {
		body, _ := json.Marshal(excerpts)
		shared["read_files"] = string(body)
		content["input_versions"] = input.Inputs
	}
	if input.SessionContext != "" {
		if !boundedText(input.SessionContext, 4000) {
			aegissError(w, 422, "invalid_session_context")
			return
		}
		shared["read_session"] = input.SessionContext
		content["shared_session"] = true
	}
	payload, _ := json.Marshal(content)
	reply, err := a.chatReply(r.Context(), project,
		execution.DiscussionPrompt(agent.Kind), payload, 1600, provider, agent, shared)
	if err != nil {
		aegissError(w, http.StatusBadGateway, "chat_unavailable")
		return
	}
	if input.Remember {
		question, err := a.store.RedactProjectText(r.Context(), a.vault, project, input.Messages[len(input.Messages)-1].Text)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		pair, _ := json.Marshal([]map[string]string{{"role": "user", "text": question}, {"role": "assistant", "text": reply}})
		if input.Thread != "" {
			title := []rune(question)
			input.Thread, err = a.store.SaveThread(r.Context(), project, thread, string(title[:min(len(title), 64)]), input.Agent, input.Model, pair)
			if err != nil {
				aegissStoreError(w, err)
				return
			}
		} else if err := a.store.UpdateDiscussion(r.Context(), project, pair); err != nil {
			aegissStoreError(w, err)
			return
		}
	}
	aegissJSON(w, http.StatusOK, map[string]any{"project": current.Name, "model_configured": true, "reply": reply, "thread": input.Thread})
}
