package runtimeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/intercept"
	"github.com/wingbywings/Aegiss/internal/intercept/jev"
	"github.com/wingbywings/Aegiss/llmrec"
)

// Freeze the selected instance for the whole retry sequence, never across calls.
func (le *LiveEngine) reviewerFor(cfg intercept.JudgeConfig) intercept.Reviewer {
	if !cfg.Jev {
		return le.reviewTool
	}
	return le.jevReviewer(cfg, false)
}
func (le *LiveEngine) jevReviewer(cfg intercept.JudgeConfig, preview bool) intercept.Reviewer {
	var j jev.Config
	var revision int
	if cfg.JevID != "" {
		le.jevMu.Lock()
		instance, err := le.jevConfig(cfg.JevID)
		le.jevMu.Unlock()
		if err != nil {
			return func(context.Context, intercept.JudgeConfig, intercept.ReviewInput) (intercept.Decision, error) {
				return intercept.Decision{Phase: "local", JevID: cfg.JevID, Failure: "instance_unavailable"}, err
			}
		}
		j = instanceConfig(instance)
		revision = instance.Revision
	} else {
		j = jev.Config{APIKey: os.Getenv("AEGISS_JEV_API_KEY"), BaseURL: os.Getenv("AEGISS_JEV_BASE_URL"), Model: os.Getenv("AEGISS_JEV_MODEL"), Proxy: os.Getenv("AEGISS_JEV_PROXY")}
	}
	j.Model, j.APIKey, j.Proxy, j.BaseURL = strings.TrimSpace(j.Model), strings.TrimSpace(j.APIKey), strings.TrimSpace(j.Proxy), strings.TrimSpace(j.BaseURL)
	if j.Model == "" {
		j.Model = jev.DefaultModel
	}
	return func(ctx context.Context, c intercept.JudgeConfig, input intercept.ReviewInput) (intercept.Decision, error) {
		if err := j.Validate(); err != nil {
			failure := "invalid_jev_config"
			if j.APIKey == "" {
				failure = "key_missing"
			}
			return intercept.Decision{Phase: "local", Failure: failure, JevID: c.JevID, JevRevision: revision, ModelName: j.Model}, err
		}
		if preview {
			d, err := j.Preview(input, c.Prompt, 0)
			d.JevID, d.JevRevision, d.ModelName = c.JevID, revision, j.Model
			return d, err
		}
		d, u, err := j.ReviewWithUsage(ctx, input, c.Prompt, c.ConfidenceThreshold, 0)
		d.JevID, d.JevRevision, d.ModelName = c.JevID, revision, j.Model
		d.InputTokens, d.OutputTokens = u.InputTokens, u.OutputTokens
		if err != nil {
			var upstream *jev.HTTPError
			var network net.Error
			switch {
			case d.Phase == "local":
				if d.Failure == "" {
					d.Failure = "invalid_jev_config"
				}
			case errors.As(err, &upstream):
				d.Failure = fmt.Sprintf("jev_http_%d", upstream.Status)
			case errors.As(err, &network):
				d.Failure = "network_error"
			default:
				d.Failure = "invalid_jev_response"
			}
		}
		return d, err
	}
}
func (le *LiveEngine) reviewTool(ctx context.Context, cfg intercept.JudgeConfig, input intercept.ReviewInput) (intercept.Decision, error) {
	if cfg.Jev {
		return le.reviewerFor(cfg)(ctx, cfg, input)
	}
	ctx = llmrec.WithAttribution(ctx, llmrec.Attribution{ProjectID: intercept.ContextInfoFrom(ctx).ProjectID, Worker: "judge"})
	e := le.engine.Load()
	var provider llm.Provider
	var stream bool
	d := intercept.Decision{ProfileID: cfg.ProfileID}
	if cfg.ProfileID > 0 {
		for _, m := range e.ResolveAllPlanningModels(ctx) {
			if m.ProfileID == cfg.ProfileID {
				provider, stream, d.ModelName = m.Provider, m.Stream, m.Name
				break
			}
		}
	} else {
		pool, models := e.ResolveLLMPool(ctx, db.AgentRole{})
		if pool != nil && len(models) > 0 {
			provider, stream, d.ModelName = pool, models[0].Stream, "pool"
		}
	}
	if provider == nil {
		d.Phase = "local"
		d.Failure = "model_unavailable"
		return d, errors.New("approval model unavailable")
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return d, err
	}
	temp := 0.0
	req := llm.CompletionRequest{System: []string{cfg.Prompt}, Messages: []llm.Message{llm.UserText(string(raw))}, MaxTokens: 1024, Temperature: &temp, Thinking: "disabled"}
	var b strings.Builder
	if stream {
		for ev, err := range provider.Stream(ctx, req) {
			if err != nil {
				return d, err
			}
			if ev.Type == llm.SETextDelta {
				b.WriteString(ev.Text)
			}
			d.InputTokens = max(d.InputTokens, ev.Usage.InputTokens)
			d.OutputTokens = max(d.OutputTokens, ev.Usage.OutputTokens)
			d.CacheRead = max(d.CacheRead, ev.Usage.CacheReadTokens)
			d.CacheWrite = max(d.CacheWrite, ev.Usage.CacheWriteTokens)
		}
	} else {
		msg, _, u, err := provider.Complete(ctx, req)
		d.InputTokens, d.OutputTokens = u.InputTokens, u.OutputTokens
		d.CacheRead, d.CacheWrite = u.CacheReadTokens, u.CacheWriteTokens
		if err != nil {
			return d, err
		}
		for _, v := range msg.Content {
			if v.Type == llm.BlockText {
				b.WriteString(v.Text)
			}
		}
	}
	verdict := intercept.ParseVerdict(b.String())
	d.Action, d.Reason = verdict.Action, verdict.Reason
	return d, nil
}
