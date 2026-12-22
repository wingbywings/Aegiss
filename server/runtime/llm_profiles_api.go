package runtimeapi

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/modelprovider"
	"github.com/wingbywings/Aegiss/llmpool"
)

func (a *aegissAPI) registerLLM(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/llm/bindings", a.auth(func(w http.ResponseWriter, r *http.Request) {
		items, err := a.store.ModelBindings(r.Context())
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, 200, items)
	}))
	mux.HandleFunc("PATCH /api/v1/llm/routes", a.auth(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Items  []db.RouteChange `json:"items"`
			Before []int64          `json:"before"`
			Order  []int64          `json:"order"`
		}
		if !aegissDecode(w, r, &req) {
			return
		}
		if req.Order != nil || req.Before != nil {
			err := a.store.SetLLMOrder(r.Context(), req.Before, req.Order)
			if errors.Is(err, db.ErrAegissStale) {
				aegissError(w, http.StatusConflict, "model_order_changed")
			} else if err != nil {
				aegissStoreError(w, err)
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
			return
		}
		slices.SortFunc(req.Items, func(a, b db.RouteChange) int {
			if a.ID < b.ID {
				return -1
			}
			if a.ID > b.ID {
				return 1
			}
			return 0
		})
		if err := a.store.ReorderModels(r.Context(), req.Items); err != nil {
			aegissStoreError(w, err)
			return
		}
		w.WriteHeader(204)
	}))
	mux.HandleFunc("GET /api/v1/llm/profiles", a.auth(a.listLLMProfiles))
	mux.HandleFunc("POST /api/v1/llm/profiles/import", a.auth(a.importInstanceModels))
	mux.HandleFunc("PATCH /api/v1/llm/profiles/{id}/status", a.auth(a.setLLMStatus))
	mux.HandleFunc("PATCH /api/v1/llm/profiles/{id}/route", a.auth(a.setLLMRoute))
	mux.HandleFunc("POST /api/v1/llm/profiles", a.auth(a.saveLLMProfile))
	mux.HandleFunc("PUT /api/v1/llm/profiles/{id}", a.auth(a.saveLLMProfile))
	mux.HandleFunc("DELETE /api/v1/llm/profiles/{id}", a.auth(a.deleteLLMProfile))
	mux.HandleFunc("POST /api/v1/llm/profiles/{id}/activate", a.auth(a.activateLLMProfile))
	mux.HandleFunc("POST /api/v1/llm/profiles/{id}/test", a.auth(a.testLLMProfile))
	mux.HandleFunc("POST /api/v1/llm/models/fetch", a.auth(a.fetchUpstreamModels))
	mux.HandleFunc("POST /api/v1/llm/test-draft", a.auth(a.testLLMDraft))
	mux.HandleFunc("GET /api/v1/llm/health", a.auth(a.llmHealth))
	mux.HandleFunc("POST /api/v1/llm/health/{id}/reset", a.auth(a.resetLLMHealth))
	mux.HandleFunc("GET /api/v1/llm/retry-policy", a.auth(a.getLLMRetryPolicy))
	mux.HandleFunc("GET /api/v1/llm/records", a.auth(a.listLLMRecords))
	mux.HandleFunc("GET /api/v1/llm/records/{id}", a.auth(a.getLLMRecord))
	mux.HandleFunc("GET /api/v1/llm/recording", a.auth(a.getLLMRecording))
	mux.HandleFunc("PUT /api/v1/llm/recording", a.auth(a.setLLMRecording))
}

func (a *aegissAPI) listLLMProfiles(w http.ResponseWriter, r *http.Request) {
	items, err := a.store.ListLLMProfiles(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	usable := []int64{}
	source := "none"
	models := a.engine.ResolveAllPlanningModels(r.Context())
	for _, model := range models {
		if model.ProfileID == 0 {
			source = "instance"
			continue
		}
		source = "pool"
		usable = append(usable, model.ProfileID)
	}
	type instanceSummary struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Excluded bool   `json:"excluded"`
		Conflict bool   `json:"conflict"`
	}
	summaries := []instanceSummary{}
	instances := []string{}
	for _, p := range a.engine.InstanceProfiles {
		instances = append(instances, p.InstanceModelID)
		conflict := slices.ContainsFunc(items, func(item *db.LLMProfile) bool {
			return item.InstanceModelID != p.InstanceModelID && (item.Name == p.Name || (item.Format == p.Format && item.Model == p.Model && strings.TrimRight(item.BaseURL, "/") == strings.TrimRight(p.BaseURL, "/")))
		})
		summaries = append(summaries, instanceSummary{p.InstanceModelID, p.Name, p.PoolExclude, conflict})
	}
	for _, p := range items {
		if p.InstanceModelID != "" {
			if current, ok := a.engine.ResolveProfile(p); ok {
				// Never expose the original proxy, secret URL or API key.
				p.Model, p.Format, p.FromEnvironment = current.Model, current.Format, current.FromEnvironment
				p.ThinkingType, p.ReasoningEffort, p.MaxTokensField = current.ThinkingType, current.ReasoningEffort, current.MaxTokensField
				p.Priced, p.InputMicros, p.OutputMicros = current.Priced, current.InputMicros, current.OutputMicros
				if !strings.ContainsAny(current.BaseURL, "@?#") {
					p.BaseURL = current.BaseURL
				}
			}
		}
	}
	chatRoles := map[string]any{}
	for _, key := range []string{"auto", "assistant", "research_planner"} {
		role, err := a.store.GlobalRole(r.Context(), key)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		if role.Model != "" {
			chatRoles[key] = map[string]any{"model": a.engine.PreferredModel(models, role), "locked": role.Locked}
		}
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"chat_roles": chatRoles,
		"items":      items, "source": source, "usable": usable, "instances": instances, "connections": summaries,
		"default_model": a.engine.PreferredModel(models, db.AgentRole{}),
	})
}

func (a *aegissAPI) importInstanceModels(w http.ResponseWriter, r *http.Request) {
	var req struct{}
	if !aegissDecode(w, r, &req) {
		return
	}
	n, err := a.store.LinkInstanceModels(r.Context(), a.engine.InstanceProfiles)
	if errors.Is(err, db.ErrModelConflict) {
		aegissError(w, http.StatusConflict, "model_conflict")
		return
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]int{"added": n})
}

func (a *aegissAPI) setLLMStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	var req struct {
		Disabled *bool `json:"disabled"`
	}
	if !ok || !aegissDecode(w, r, &req) {
		return
	}
	if req.Disabled == nil {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_llm_profile")
		return
	}
	err := a.store.SetLLMDisabled(r.Context(), id, *req.Disabled)
	if errors.Is(err, db.ErrLLMProfileNotFound) {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *aegissAPI) setLLMRoute(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	var req struct {
		Priority int32 `json:"priority"`
		Excluded bool  `json:"pool_exclude"`
	}
	if !ok || !aegissDecode(w, r, &req) {
		return
	}
	err := a.store.SetLLMRoute(r.Context(), id, int(req.Priority), req.Excluded)
	if errors.Is(err, db.ErrLLMProfileNotFound) {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type llmProfilePayload struct {
	Name             string  `json:"name"`
	Format           string  `json:"format"`
	BaseURL          string  `json:"base_url"`
	Proxy            string  `json:"proxy"`
	Model            string  `json:"model"`
	APIKey           string  `json:"api_key"`
	RatePerSecond    float64 `json:"rate_per_second"`
	RatePerMinute    float64 `json:"rate_per_minute"`
	ContextWindowK   int     `json:"context_window_k"`
	ThinkingType     string  `json:"thinking_type"`
	ReasoningEffort  string  `json:"reasoning_effort"`
	IsDefault        bool    `json:"is_default"`
	Priority         *int    `json:"priority"`
	PoolExclude      bool    `json:"pool_exclude"`
	Streaming        *bool   `json:"streaming"`
	MaxTokens        int     `json:"max_tokens"`
	MaxTokensField   string  `json:"max_tokens_field"`
	SessionHeaderKey string  `json:"session_header_key"`
	Priced           bool    `json:"priced"`
	InputMicros      int64   `json:"input_micros"`
	OutputMicros     int64   `json:"output_micros"`
}

func validLLMFormat(f string) bool {
	switch f {
	case "openai", "anthropic", "openai-responses", "gemini":
		return true
	default:
		return false
	}
}

func (a *aegissAPI) saveLLMProfile(w http.ResponseWriter, r *http.Request) {
	var id int64
	if raw := r.PathValue("id"); raw != "" {
		var ok bool
		id, ok = aegissID(w, r, "id")
		if !ok {
			return
		}
	}
	var req llmProfilePayload
	if !aegissDecode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Format = strings.TrimSpace(req.Format)
	req.Model = strings.TrimSpace(req.Model)
	if req.Name == "" || !validLLMFormat(req.Format) || req.Model == "" || req.RatePerSecond < 0 || req.RatePerMinute < 0 || req.ContextWindowK < 0 || req.MaxTokens < 0 || req.InputMicros < 0 || req.OutputMicros < 0 {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_llm_profile")
		return
	}
	streaming := true
	if req.Streaming != nil {
		streaming = *req.Streaming
	}
	p := &db.LLMProfile{
		ID:              id,
		Name:            req.Name,
		Format:          req.Format,
		BaseURL:         strings.TrimSpace(req.BaseURL),
		Proxy:           strings.TrimSpace(req.Proxy),
		Model:           req.Model,
		APIKey:          strings.TrimSpace(req.APIKey),
		RatePerSecond:   req.RatePerSecond,
		RatePerMinute:   req.RatePerMinute,
		ContextWindowK:  req.ContextWindowK,
		ThinkingType:    strings.TrimSpace(req.ThinkingType),
		ReasoningEffort: strings.TrimSpace(req.ReasoningEffort),
		IsDefault:       req.IsDefault,

		PoolExclude:      req.PoolExclude,
		Streaming:        streaming,
		MaxTokens:        req.MaxTokens,
		MaxTokensField:   strings.TrimSpace(req.MaxTokensField),
		SessionHeaderKey: strings.TrimSpace(req.SessionHeaderKey),
		Priced:           req.Priced,
		InputMicros:      req.InputMicros,
		OutputMicros:     req.OutputMicros,
	}
	if id > 0 && p.APIKey == "" {
		if _, ok := a.resolveDraftKey(r, id, "", p.Format, p.BaseURL, p.Proxy); !ok {
			aegissError(w, http.StatusUnprocessableEntity, "replace_model_key")
			return
		}
	}
	save := a.store.SaveLLMConnection
	if req.Priority != nil {
		p.Priority = *req.Priority
		save = a.store.SaveLLMProfile
	}
	savedID, err := save(r.Context(), p)
	if errors.Is(err, db.ErrLockedModel) {
		aegissError(w, 409, db.ErrLockedModel.Error())
		return
	}
	if err != nil {
		if errors.Is(err, db.ErrLLMProfileNotFound) {
			aegissError(w, http.StatusNotFound, "not_found")
			return
		}
		aegissStoreError(w, err)
		return
	}
	saved, err := a.store.GetLLMProfile(r.Context(), savedID)
	if err != nil || saved == nil {
		aegissJSON(w, http.StatusOK, map[string]any{"id": savedID})
		return
	}
	saved.APIKey = ""
	status := http.StatusOK
	if id == 0 {
		status = http.StatusCreated
	}
	aegissJSON(w, status, saved)
}

func (a *aegissAPI) deleteLLMProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	profile, err := a.store.GetLLMProfile(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if profile != nil && profile.InstanceModelID != "" {
		if _, active := a.engine.ResolveProfile(profile); active {
			aegissError(w, http.StatusConflict, "configured_model_cannot_delete")
			return
		}
	}
	err = a.store.DeleteLLMProfile(r.Context(), id)
	if errors.Is(err, db.ErrLockedModel) {
		aegissError(w, 409, db.ErrLockedModel.Error())
		return
	}
	if errors.Is(err, db.ErrLLMProfileNotFound) {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	if errors.Is(err, db.ErrActiveLLMProfileDelete) {
		aegissError(w, http.StatusConflict, "active_profile_cannot_delete")
		return
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if a.engine.LLMHealth != nil {
		a.engine.LLMHealth.Reset(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *aegissAPI) activateLLMProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	err := a.store.ActivateLLMProfile(r.Context(), id)
	if errors.Is(err, db.ErrLLMProfileNotFound) {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"id": id, "is_default": true})
}

func (a *aegissAPI) testLLMProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	p, err := a.store.GetLLMProfile(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if p == nil {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	if p.Disabled {
		aegissError(w, http.StatusUnprocessableEntity, "model_disabled")
		return
	}
	p, available := a.engine.ResolveProfile(p)
	if !available {
		aegissError(w, http.StatusUnprocessableEntity, "api_key_required")
		return
	}
	cfg := execution.ProfileToConfig(p)
	lat, reply, err := modelprovider.TestConnection(r.Context(), cfg)
	if err != nil {
		reason, msg := modelprovider.TestFailure(err, "")
		aegissJSON(w, 502, map[string]any{"ok": false, "code": "model_test_failed", "reason": reason, "message": msg, "error": msg})
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"latency_ms": lat.Milliseconds(),
		"reply":      reply,
	})
}

func (a *aegissAPI) resolveDraftKey(r *http.Request, id int64, rawKey, format, baseURL, proxy string) (string, bool) {
	key := strings.TrimSpace(rawKey)
	if key != "" || id <= 0 || a.store == nil {
		return key, true
	}
	p, err := a.store.GetLLMProfile(r.Context(), id)
	if err != nil || p == nil || p.InstanceModelID != "" || p.Format != format || p.BaseURL != strings.TrimSpace(baseURL) || p.Proxy != strings.TrimSpace(proxy) {
		return "", false
	}
	return strings.TrimSpace(p.APIKey), true
}

func (a *aegissAPI) fetchUpstreamModels(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID      int64  `json:"id"`
		Format  string `json:"format"`
		BaseURL string `json:"base_url"`
		Proxy   string `json:"proxy"`
		APIKey  string `json:"api_key"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	req.Format = strings.TrimSpace(req.Format)
	if !validLLMFormat(req.Format) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_llm_format")
		return
	}
	apiKey, ok := a.resolveDraftKey(r, req.ID, req.APIKey, req.Format, req.BaseURL, req.Proxy)
	if !ok {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	if apiKey == "" {
		aegissError(w, http.StatusUnprocessableEntity, "api_key_required")
		return
	}
	models, err := modelprovider.ListUpstreamModels(r.Context(), req.Format, req.BaseURL, apiKey, req.Proxy)
	if err != nil {
		reason, msg := modelprovider.TestFailure(err, "")
		aegissJSON(w, 502, map[string]any{"ok": false, "code": "model_test_failed", "reason": reason, "message": msg, "error": msg})
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"models": models,
	})
}

func (a *aegissAPI) testLLMDraft(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID               int64  `json:"id"`
		Format           string `json:"format"`
		BaseURL          string `json:"base_url"`
		Proxy            string `json:"proxy"`
		Model            string `json:"model"`
		APIKey           string `json:"api_key"`
		ContextWindowK   int    `json:"context_window_k"`
		ThinkingType     string `json:"thinking_type"`
		ReasoningEffort  string `json:"reasoning_effort"`
		Streaming        *bool  `json:"streaming"`
		MaxTokens        int    `json:"max_tokens"`
		MaxTokensField   string `json:"max_tokens_field"`
		SessionHeaderKey string `json:"session_header_key"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	req.Format = strings.TrimSpace(req.Format)
	req.Model = strings.TrimSpace(req.Model)
	if !validLLMFormat(req.Format) || req.Model == "" {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_llm_profile")
		return
	}
	apiKey, ok := a.resolveDraftKey(r, req.ID, req.APIKey, req.Format, req.BaseURL, req.Proxy)
	if !ok {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	if apiKey == "" {
		aegissError(w, http.StatusUnprocessableEntity, "api_key_required")
		return
	}
	streaming := true
	if req.Streaming != nil {
		streaming = *req.Streaming
	}
	p := &db.LLMProfile{
		ID:               req.ID,
		Format:           req.Format,
		BaseURL:          strings.TrimSpace(req.BaseURL),
		Proxy:            strings.TrimSpace(req.Proxy),
		Model:            req.Model,
		APIKey:           apiKey,
		ContextWindowK:   req.ContextWindowK,
		ThinkingType:     strings.TrimSpace(req.ThinkingType),
		ReasoningEffort:  strings.TrimSpace(req.ReasoningEffort),
		Streaming:        streaming,
		MaxTokens:        req.MaxTokens,
		MaxTokensField:   strings.TrimSpace(req.MaxTokensField),
		SessionHeaderKey: strings.TrimSpace(req.SessionHeaderKey),
	}
	cfg := execution.ProfileToConfig(p)
	lat, reply, err := modelprovider.TestConnection(r.Context(), cfg)
	if err != nil {
		reason, msg := modelprovider.TestFailure(err, "")
		aegissJSON(w, 502, map[string]any{"ok": false, "code": "model_test_failed", "reason": reason, "message": msg, "error": msg})
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"latency_ms": lat.Milliseconds(),
		"reply":      reply,
	})
}

func (a *aegissAPI) llmHealth(w http.ResponseWriter, r *http.Request) {
	profiles, err := a.store.ListLLMProfiles(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	type item struct {
		ProfileID int64  `json:"profile_id"`
		Name      string `json:"name"`
		Model     string `json:"model"`
		Open      bool   `json:"open"`
		Fails     int    `json:"fails"`
		Trips     int    `json:"trips"`
		OpenUntil string `json:"open_until,omitempty"`
		LastError string `json:"last_error,omitempty"`
	}
	out := make([]item, 0, len(profiles))
	for _, p := range profiles {
		entry := item{ProfileID: p.ID, Name: p.Name, Model: p.Model}
		if a.engine.LLMHealth != nil {
			st := a.engine.LLMHealth.Get(p.ID)
			entry.Open = a.engine.LLMHealth.IsOpen(p.ID)
			entry.Fails = st.Fails
			entry.Trips = st.Trips
			if st.LastError != "" {
				_, entry.LastError = modelprovider.TestFailure(errors.New(st.LastError), "")
			}
			if !st.OpenUntil.IsZero() {
				entry.OpenUntil = st.OpenUntil.UTC().Format("2006-01-02T15:04:05Z")
			}
		}
		out = append(out, entry)
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (a *aegissAPI) resetLLMHealth(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	if a.engine.LLMHealth != nil {
		a.engine.LLMHealth.Reset(id)
	}
	if err := a.store.ClearLLMHealth(r.Context(), id); err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"profile_id": id, "reset": true})
}

// Report the effective schedule, including the SDK's exponential waits.
func (a *aegissAPI) getLLMRetryPolicy(w http.ResponseWriter, _ *http.Request) {
	sdk := func(attempts int) map[string]any {
		delays := make([]int64, attempts)
		for i := range delays {
			delays[i] = modelprovider.RetryDelay(i).Milliseconds()
		}
		return map[string]any{"attempts": attempts, "delays_ms": delays}
	}
	threshold, ladder := llmpool.DefaultBreakerPolicy()
	cooldowns := make([]int64, len(ladder))
	for i, d := range ladder {
		cooldowns[i] = d.Milliseconds()
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"connect":             sdk(modelprovider.ConnectRetries),
		"empty":               sdk(modelprovider.EmptyRetries),
		"intent":              map[string]any{"attempts": execution.IntentRetries, "interval_ms": execution.IntentRetryDelay.Milliseconds()},
		"breaker":             map[string]any{"attempts": threshold, "cooldowns_ms": cooldowns},
		"test_timeout_ms":     modelprovider.ConnectionTestTimeout.Milliseconds(),
		"planning_timeout_ms": a.engine.ModelCallTimeout().Milliseconds(),
		"heartbeat_ms":        execution.PlannerHeartbeat.Milliseconds(),
	})
}

func (a *aegissAPI) listLLMRecords(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	project, _ := strconv.ParseInt(q.Get("project_id"), 10, 64)
	runID, _ := strconv.ParseInt(q.Get("run_id"), 10, 64)
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("page_size"))
	filter := db.RecordFilter{Status: q.Get("status")}
	for k, dst := range map[string]*time.Time{"from": &filter.From, "to": &filter.To} {
		if raw := q.Get(k); raw != "" {
			ts, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				aegissError(w, 422, "invalid_time")
				return
			}
			*dst = ts
		}
	}
	items, total, err := a.store.FilterLLMRecords(r.Context(), project, runID, q.Get("model"), q.Get("session"), page, size, filter)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page})
}

func (a *aegissAPI) getLLMRecord(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	rec, err := a.store.GetLLMRecord(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if rec == nil {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	aegissJSON(w, http.StatusOK, rec)
}

func (a *aegissAPI) getLLMRecording(w http.ResponseWriter, r *http.Request) {
	enabled, until, err := a.store.RecordingStatus(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	bytes, err := a.store.RecordingBytes(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]any{"enabled": enabled, "until": until, "bytes": bytes})
}

func (a *aegissAPI) setLLMRecording(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
		Minutes int  `json:"minutes"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Minutes < 0 || req.Minutes > 1440 {
		aegissError(w, 422, "invalid_duration")
		return
	}
	if err := a.store.SetRecording(r.Context(), req.Enabled, req.Minutes); err != nil {
		aegissStoreError(w, err)
		return
	}
	a.getLLMRecording(w, r)
}
