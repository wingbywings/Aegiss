package execution

import (
	"cmp"
	"context"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/modelprovider"
	"github.com/wingbywings/Aegiss/llmpool"
	"github.com/wingbywings/Aegiss/llmrec"
)

// LimiterCache keeps one RequestLimiter per profile ID across Engine settings
// reloads so rolling rate-limit windows are never reset on config changes.
type LimiterCache struct {
	mu       sync.Mutex
	limiters map[int64]*modelprovider.RequestLimiter
}

func NewLimiterCache() *LimiterCache {
	return &LimiterCache{limiters: map[int64]*modelprovider.RequestLimiter{}}
}

func (c *LimiterCache) Get(profileID int64) *modelprovider.RequestLimiter {
	if c == nil || profileID <= 0 {
		return &modelprovider.RequestLimiter{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if l, ok := c.limiters[profileID]; ok {
		return l
	}
	l := &modelprovider.RequestLimiter{}
	c.limiters[profileID] = l
	return l
}

// NewLLMHealthRegistry builds the process-wide circuit-breaker registry backed
// by PostgreSQL persistence so cooling-off windows survive restarts.
func NewLLMHealthRegistry(ctx context.Context, store *db.AegissStore) *llmpool.Registry {
	if store == nil {
		return llmpool.NewRegistry(nil, nil)
	}
	persist := func(id int64, st llmpool.State) {
		h := db.LLMHealth{
			ProfileID: id,
			Fails:     st.Fails,
			Trips:     st.Trips,
			LastError: st.LastError,
		}
		if !st.OpenUntil.IsZero() {
			t := st.OpenUntil
			h.OpenUntil = &t
		}
		go func() {
			saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := store.SaveLLMHealth(saveCtx, h); err != nil {
				log.Printf("[llmpool] persist circuit breaker failed: %v", err)
			}
		}()
	}
	forget := func(id int64) {
		go func() {
			saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = store.ClearLLMHealth(saveCtx, id)
		}()
	}
	reg := llmpool.NewRegistry(persist, forget)
	if rows, err := store.LoadLLMHealth(ctx); err == nil {
		for _, h := range rows {
			st := llmpool.State{Fails: h.Fails, Trips: h.Trips, LastError: h.LastError, LastAt: h.LastAt}
			if h.OpenUntil != nil {
				st.OpenUntil = *h.OpenUntil
			}
			reg.Restore(h.ProfileID, st)
			if st.OpenUntil.After(time.Now()) {
				log.Printf("[llmpool] restored circuit breaker for profile #%d until %s", h.ProfileID, st.OpenUntil.Format(time.RFC3339))
			}
		}
	}
	return reg
}

func ProfileToConfig(p *db.LLMProfile) modelprovider.Config {
	cfg := modelprovider.ConfigFrom(p.Format, p.Model, p.BaseURL, p.APIKey, p.Proxy)
	cfg.RatePerSecond = p.RatePerSecond
	cfg.RatePerMinute = p.RatePerMinute
	cfg.ContextWindowK = p.ContextWindowK
	cfg.ThinkingType = p.ThinkingType
	cfg.ReasoningEffort = p.ReasoningEffort
	cfg.Stream = p.Streaming
	cfg.MaxTokens = p.MaxTokens
	cfg.MaxTokensField = p.MaxTokensField
	cfg.SessionHeaderKey = p.SessionHeaderKey
	return cfg
}

// ResolveProfile uses the current instance snapshot for a linked model.
// Never combine a stored endpoint with credentials from an instance.
func (e Engine) ResolveProfile(row *db.LLMProfile) (*db.LLMProfile, bool) {
	if row.InstanceModelID == "" {
		return row, row.APIKey != ""
	}
	for _, p := range e.InstanceProfiles {
		if p.InstanceModelID == row.InstanceModelID {
			p.Disabled = row.Disabled
			p.ID, p.Name, p.Priority, p.PoolExclude, p.IsDefault = row.ID, row.Name, row.Priority, row.PoolExclude, row.IsDefault
			p.Streaming, p.MaxTokens, p.ContextWindowK = row.Streaming, row.MaxTokens, row.ContextWindowK
			p.RatePerSecond, p.RatePerMinute = row.RatePerSecond, row.RatePerMinute
			return &p, p.APIKey != ""
		}
	}
	return nil, false
}

// ResolveAllPlanningModels selects one source before applying role and fallback rules.
func (e Engine) ResolveAllPlanningModels(ctx context.Context) []PlanningModel {
	if e.Store != nil {
		profiles, err := e.Store.AllKeyedLLMProfiles(ctx)
		if err == nil && len(profiles) > 0 {
			var built []PlanningModel
			for _, row := range profiles {
				p, ok := e.ResolveProfile(row)
				if !ok {
					continue
				}
				cfg := ProfileToConfig(p)
				prov, err := cfg.NewProviderWithLimiter(e.LLMLimiters.Get(p.ID))
				if err != nil {
					log.Printf("[llmpool] skip profile #%d (%s): %v", p.ID, p.Name, err)
					continue
				}
				prov = e.wrapRecordedProvider(prov, p)
				built = append(built, PlanningModel{
					InstanceModelID: p.InstanceModelID,
					ProfileID:       p.ID,
					ProfileName:     p.Name,
					ModelID:         p.Model,
					Format:          p.Format,
					Provider:        prov,
					Name:            p.Name,
					Price:           db.ModelPricing{Priced: p.Priced || p.InputMicros > 0 || p.OutputMicros > 0, Input: p.InputMicros, Output: p.OutputMicros},
					Excluded:        p.PoolExclude && !p.IsDefault,
					Priority:        p.Priority,
					IsDefault:       p.IsDefault,
					Stream:          p.Streaming,
					MaxTokens:       p.MaxTokens,
					WindowK:         p.ContextWindowK,
				})
			}
			return built
		}
		// Registered instance connections follow the same switches as Web
		// profiles. Never resurrect them from the raw configuration.
		if len(e.InstanceProfiles) != 0 || err != nil {
			return nil
		}
	}
	return e.allPlanningModels()
}

func (e Engine) DefaultPlannerProvider(ctx context.Context) (llm.Provider, string, bool) {
	pool, models := e.ResolveLLMPool(ctx, db.AgentRole{})
	if pool == nil {
		return nil, "", false
	}
	return pool, models[0].Name, true
}

func (e Engine) ResolvePlanningModels(ctx context.Context, role db.AgentRole) []PlanningModel {
	return orderResolvedModels(e.ResolveAllPlanningModels(ctx), role, e.LLMHealth)
}

// PreferredModel previews a role's first choice from one shared catalog
// snapshot. The pool may pick another model once it sees the actual request.
func (e Engine) PreferredModel(models []PlanningModel, role db.AgentRole) string {
	ordered := orderResolvedModels(models, role, e.LLMHealth)
	if len(ordered) == 0 {
		return ""
	}
	return cmp.Or(ordered[0].ModelID, ordered[0].Name)
}

func orderResolvedModels(models []PlanningModel, role db.AgentRole, health *llmpool.Registry) []PlanningModel {
	available := slices.DeleteFunc(slices.Clone(models), func(model PlanningModel) bool { return model.Excluded })
	var ordered []PlanningModel
	if role.Model != "" {
		// Prefer the selected profile name over another connection's upstream ID.
		named := slices.ContainsFunc(models, func(m PlanningModel) bool { return m.Name == role.Model })
		for _, model := range models {
			if model.Name == role.Model || (!named && model.ModelID == role.Model) {
				if role.Locked {
					return []PlanningModel{model}
				}
				ordered = append(ordered, model)
				for _, fallback := range available {
					if fallback.Name != model.Name {
						ordered = append(ordered, fallback)
					}
				}
				return deprioritizeTripped(ordered, health)
			}
		}
		if role.Locked {
			return nil
		}
	}
	return deprioritizeTripped(available, health)
}

func deprioritizeTripped(models []PlanningModel, health *llmpool.Registry) []PlanningModel {
	if health == nil || len(models) < 2 {
		return models
	}
	var healthy, cooling []PlanningModel
	for _, m := range models {
		if m.ProfileID > 0 && health.IsOpen(m.ProfileID) {
			cooling = append(cooling, m)
		} else {
			healthy = append(healthy, m)
		}
	}
	if len(healthy) == 0 {
		return models
	}
	return append(healthy, cooling...)
}

// Prefer the selected connection even if excluded from automatic fallback.
// Instance IDs survive renames and linking the connection into the pool.
func (e Engine) ResolveChatPool(ctx context.Context, chat *db.Conversation) (*llmpool.Pool, []PlanningModel) {
	all := e.ResolveAllPlanningModels(ctx)
	var selected *PlanningModel
	var rest []PlanningModel
	for _, m := range all {
		if (chat.LLMProfileID != nil && m.ProfileID == *chat.LLMProfileID) ||
			(chat.InstanceModelID != "" && m.InstanceModelID == chat.InstanceModelID) {
			cp := m
			selected = &cp
			continue
		}
		if !m.Excluded {
			rest = append(rest, m)
		}
	}
	ordered := deprioritizeTripped(rest, e.LLMHealth)
	if selected != nil {
		ordered = append([]PlanningModel{*selected}, ordered...)
	}
	return e.buildLLMPool(ordered), ordered
}

// ResolveLLMPool builds an llmpool.Pool for ReAct agent sessions (Planner /
// Worker / Chat / Main), honoring PG llm_profiles, circuit breaker health,
// rate limiters, and fallback order. Returns nil if no model is configured.
func (e Engine) ResolveLLMPool(ctx context.Context, role db.AgentRole) (*llmpool.Pool, []PlanningModel) {
	models := e.ResolvePlanningModels(ctx, role)
	if len(models) == 0 {
		return nil, nil
	}
	return e.buildLLMPool(models), models
}

func (e Engine) buildLLMPool(models []PlanningModel) *llmpool.Pool {
	if len(models) == 0 {
		return nil
	}
	members := make([]*llmpool.Member, 0, len(models))
	for i, m := range models {
		rank := m.Priority
		// The persisted catalog is already ordered, including any role or
		// chat override. Keep that order even for legacy equal priorities.
		if m.ProfileID > 0 || i == 0 || m.IsDefault {
			rank = llmpool.RankActive - i
		}
		id := m.ProfileID
		if id == 0 {
			id = int64(i + 1)
		}
		window := m.WindowK * 1000
		if window <= 0 {
			window = 200_000
		}
		members = append(members, &llmpool.Member{
			ID:           id,
			Name:         m.Name,
			Model:        cmp.Or(m.ModelID, m.Name),
			Format:       m.Format,
			Priority:     m.Priority,
			Active:       m.IsDefault || i == 0,
			Rank:         rank,
			WindowTokens: window,
			Prov:         meteredMember{m.Provider, m.Name, m.Price},
		})
	}
	// Synthetic instance IDs must never affect persistent profile health.
	if models[0].ProfileID == 0 {
		return llmpool.New(members, nil)
	}
	return llmpool.New(members, e.LLMHealth)
}

// RecordLLMWire persists one LLM call's normalized and raw HTTP wire bodies
// into public.llm_records when recording is enabled, applying project secret
// redaction before storage.
func (e Engine) RecordLLMWire(ctx context.Context, projectID, runID int64, sessionID, worker, profileName, modelName string, latencyMs int, usage llm.Usage, reqSummary, respSummary string, capt *llmrec.Capture, callErr error) {
	if e.Store == nil || !e.Store.LLMRecordingEnabled(ctx) {
		return
	}
	redact := func(s string) string { return s }
	if e.ProjectRedactor != nil && projectID > 0 {
		if r, err := e.ProjectRedactor(ctx, projectID); err == nil && r != nil {
			redact = r
		}
	}
	status := "ok"
	errText := ""
	if callErr != nil {
		status = "error"
		errText = redact(callErr.Error())
	}
	rawReq := ""
	rawResp := ""
	if capt != nil {
		rawReq = redact(capt.RawRequest())
		rawResp = redact(capt.RawResponse())
	}
	var projPtr, runPtr *int64
	if projectID > 0 {
		p := projectID
		projPtr = &p
	}
	if runID > 0 {
		r := runID
		runPtr = &r
	}
	rec := &db.LLMRecord{
		ProjectID:    projPtr,
		RunID:        runPtr,
		Model:        modelName,
		ProfileName:  profileName,
		SessionID:    sessionID,
		Worker:       worker,
		LatencyMs:    latencyMs,
		InputTokens:  usage.InputTokens,
		OutputTokens: usage.OutputTokens,
		CacheRead:    usage.CacheReadTokens,
		CacheWrite:   usage.CacheWriteTokens,
		Status:       status,
		Error:        errText,
		RequestBody:  redact(reqSummary),
		ResponseBody: redact(respSummary),
		RawRequest:   rawReq,
		RawResponse:  rawResp,
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
	defer cancel()
	if err := e.Store.InsertLLMRecord(saveCtx, rec); err != nil {
		log.Printf("[llmrec] insert llm_record failed: %v", err)
	}
}

func (e Engine) wrapRecordedProvider(prov llm.Provider, p *db.LLMProfile) llm.Provider {
	if prov == nil || p == nil || e.Store == nil {
		return prov
	}
	if llmrec.IsWrapped(prov) {
		return prov
	}
	return llmrec.Wrap(
		prov,
		p.Model,
		p.Name,
		p.ThinkingType,
		p.ReasoningEffort,
		func() bool {
			qctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return e.Store.LLMRecordingEnabled(qctx)
		},
		func(callCtx context.Context, entry llmrec.RecordEntry) {
			e.RecordLLMWire(
				callCtx,
				entry.ProjectID,
				entry.RunID,
				entry.SessionID,
				entry.Worker,
				entry.ProfileName,
				entry.Model,
				entry.LatencyMs,
				entry.Usage,
				entry.RequestBody,
				entry.ResponseBody,
				entry.Capture,
				entry.Err,
			)
		},
	)
}

func withCallCapture(ctx context.Context, sessionID string) (context.Context, *llmrec.Capture) {
	ctx = transcript.WithSessionID(ctx, sessionID)
	return llmrec.NewCapture(ctx)
}
