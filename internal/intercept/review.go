package intercept

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"github.com/wingbywings/Aegiss/internal/credential"
)

const JevPolicyLimit = 6000

var ErrJevPolicyTooLong = errors.New("Jev 补充审批策略不能超过 6000 字节")

const configKey = "approval_review_v1"

type Config struct {
	Tools string      `json:"tools"`
	Judge JudgeConfig `json:"judge"`
}
type JudgeConfig struct {
	Enabled                bool    `json:"enabled"`
	ProfileID              int64   `json:"profile_id"`
	Jev                    bool    `json:"jev"`
	JevID                  string  `json:"jev_id,omitempty"`
	Prompt                 string  `json:"prompt"`
	TimeoutSeconds         int     `json:"timeout_seconds"`
	RetryCount             int     `json:"retry_count"`
	RetryIntervalMS        int     `json:"retry_interval_ms"`
	FailAction             string  `json:"fail_action"`
	AskTimeoutSeconds      int     `json:"ask_timeout_seconds"`
	AskTimeoutAction       string  `json:"ask_timeout_action"`
	IncompleteScriptAction string  `json:"incomplete_script_action"`
	ConfidenceThreshold    float64 `json:"confidence_threshold"`
}

func DefaultConfig() Config {
	return Config{Tools: "*", Judge: JudgeConfig{
		TimeoutSeconds: 15, RetryCount: 3, RetryIntervalMS: defaultJudgeRetryIntervalMS,
		FailAction: "ask", AskTimeoutSeconds: 300, AskTimeoutAction: "deny",
		IncompleteScriptAction: "model", ConfidenceThreshold: 0.55,
	}}
}

func (cfg Config) Validate() error {
	j := cfg.Judge
	if len(cfg.Tools) > 16384 || len(j.Prompt) > 32768 || strings.TrimSpace(cfg.Tools) == "" {
		return fmt.Errorf("invalid tool list or prompt")
	}
	for _, p := range strings.Split(cfg.Tools, ",") {
		if _, err := filepath.Match(strings.TrimSpace(p), ""); err != nil || strings.TrimSpace(p) == "" {
			return fmt.Errorf("invalid tool pattern")
		}
	}
	if len(j.JevID) > 64 || j.JevID != "" && (!j.Jev || j.ProfileID != 0) {
		return fmt.Errorf("invalid Jev selection")
	}
	if j.ProfileID < 0 || j.TimeoutSeconds < 1 || j.TimeoutSeconds > 3600 || j.AskTimeoutSeconds < 0 || j.AskTimeoutSeconds > 31536000 || math.IsNaN(j.ConfidenceThreshold) || j.ConfidenceThreshold < 0 || j.ConfidenceThreshold > 1 {
		return fmt.Errorf("invalid judge limits")
	}
	if j.FailAction != "ask" && j.FailAction != "deny" && j.FailAction != "allow" || j.AskTimeoutAction != "allow" && j.AskTimeoutAction != "deny" || j.IncompleteScriptAction != "ask" && j.IncompleteScriptAction != "model" {
		return fmt.Errorf("invalid judge policy")
	}
	if err := j.ValidateRetry(); err != nil {
		return err
	}
	if j.Jev && len(strings.TrimSpace(j.Prompt)) > JevPolicyLimit {
		return ErrJevPolicyTooLong
	}
	return nil
}

func (c *Coordinator) Config(ctx context.Context) (Config, error) {
	c.cacheMu.RLock()
	cached := c.config
	c.cacheMu.RUnlock()
	if cached != nil {
		return *cached, nil
	}
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if c.config != nil {
		return *c.config, nil
	}
	cfg := DefaultConfig()
	raw, ok, err := c.store.GetSystemSetting(ctx, configKey)
	if err != nil {
		return cfg, err
	}
	if ok {
		if err = json.Unmarshal([]byte(raw), &cfg); err != nil {
			return cfg, err
		}
	}
	cfg.Judge.Prompt = NormalizeJudgePrompt(cfg.Judge.Prompt)
	if err = cfg.Validate(); err != nil && !errors.Is(err, ErrJevPolicyTooLong) {
		return cfg, err
	}
	c.config = &cfg
	return cfg, nil
}
func (c *Coordinator) SaveConfig(ctx context.Context, cfg Config) error {
	cfg.Judge.Prompt = NormalizeJudgePrompt(cfg.Judge.Prompt)
	if err := cfg.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err = c.store.SetSystemSetting(ctx, configKey, string(raw)); err == nil {
		c.InvalidateCache()
	}
	return err
}

type Reviewer func(context.Context, JudgeConfig, ReviewInput) (Decision, error)
type redactKey struct{}

func redactor(ctx context.Context) func(string) string {
	if r, ok := ctx.Value(redactKey{}).(func(string) string); ok && r != nil {
		return r
	}
	return func(s string) string { return s }
}
func cleanJSON(raw []byte, r func(string) string) []byte {
	b, err := credential.RedactArguments(raw, r)
	if err != nil {
		return []byte("null")
	}
	return b
}

func (c *Coordinator) Prepare(ctx context.Context) (context.Context, error) {
	id := ContextInfoFrom(ctx).ProjectID
	if c.Redact == nil || id == 0 {
		return ctx, nil
	}
	r, err := c.Redact(ctx, id)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, redactKey{}, r), nil
}

// NeedsJudge keeps policy read failures on the guarded path, where Judge denies them.
func (c *Coordinator) NeedsJudge(ctx context.Context, tool string) bool {
	if c == nil || c.store == nil {
		return false
	}
	cfg, err := c.Config(ctx)
	return err != nil || (cfg.Judge.Enabled && matchToolPattern(cfg.Tools, tool))
}

// Judge runs only after all applicable deterministic rules have missed.
func (c *Coordinator) Judge(ctx context.Context, tool string, input []byte) Decision {
	if c == nil || c.store == nil {
		return Decision{}
	}
	cfg, err := c.Config(ctx)
	if err != nil {
		return Decision{Matched: true, Action: "deny", Reason: "Approval policy unavailable"}
	}
	j := cfg.Judge
	if !j.Enabled || !matchToolPattern(cfg.Tools, tool) {
		return Decision{}
	}
	if ctx.Value(redactKey{}) == nil && ContextInfoFrom(ctx).ProjectID > 0 && c.Redact != nil {
		ctx, err = c.Prepare(ctx)
		if err != nil {
			return Decision{Matched: true, Action: "deny", Reason: "Approval redaction unavailable"}
		}
	}
	reviewID := rand.Text()
	if strings.TrimSpace(j.Prompt) == "" {
		j.Prompt = DefaultJudgePrompt
	}
	j.Prompt = redactor(ctx)(j.Prompt)
	if !j.Jev {
		j.Prompt = EffectiveJudgePrompt(j.Prompt)
	}
	args, err := BuildReviewInput(ctx, tool, input)
	var safe ReviewInput
	if err == nil {
		safe, err = redactReviewInput(args, redactor(ctx))
	}
	var d Decision
	var evidence []byte
	if err != nil {
		d.Action = "ask"
		d.Reason = "审查输入无效，需人工确认"
		if errors.Is(err, credential.ErrSensitiveKey) {
			d.Failure = "sensitive_argument_key"
			d.Reason = "参数键包含项目凭据，已隐藏参数并停止送审，需人工确认"
			j.AskTimeoutAction = "deny"
		}
	} else {
		evidence, err = json.Marshal(safe)
		if err != nil || safe.Tool == "" {
			return Decision{Matched: true, Action: "deny", Reason: "Invalid review evidence"}
		}
		if j.Jev && len(strings.TrimSpace(j.Prompt)) > JevPolicyLimit {
			err = ErrJevPolicyTooLong
		} else if c.Reviewer == nil && c.ReviewerFor == nil {
			err = fmt.Errorf("reviewer unavailable")
		} else {
			rv := c.Reviewer
			if c.ReviewerFor != nil {
				rv = c.ReviewerFor(j)
			}
			d, err = reviewWithRetry(ctx, j, rv, safe, c.observeReview(ctx, reviewID, j))
		}
		if err != nil {
			d.Action = j.FailAction
			if errors.Is(err, ErrJevPolicyTooLong) {
				d.Action = "ask"
				d.Failure = "policy_too_long"
			}
			if d.Failure == "" {
				d.Failure = "review_unavailable"
			}
			d.Reason = "模型审批失败，按失败策略处理 (" + d.Failure + ")"
			if d.Failure == "policy_too_long" {
				d.Reason = ErrJevPolicyTooLong.Error() + "，需人工确认"
			}
		}
		if j.Jev {
			d = applyJevEvidencePolicy(args, d)
		} else {
			d = applyIncompleteScriptPolicy(args, d, j.IncompleteScriptAction)
		}
	}
	d.Matched = true
	d.ModelFallback = true
	d.ReviewID = reviewID
	if d.ProfileID != 0 {
		j.ProfileID = d.ProfileID
	}
	raw, _ := json.Marshal(struct {
		Config        JudgeConfig
		Model, Policy string
		Revision      int
	}{j, d.ModelName, d.PolicyDigest, d.JevRevision})
	d.ConfigDigest = digestInput(raw)
	if len(evidence) > 0 {
		d.ModelInput = evidence
		d.ModelInputDigest = digestInput(evidence)
	}
	d.TimeoutEnabled = j.AskTimeoutSeconds > 0
	d.TimeoutSeconds = j.AskTimeoutSeconds
	d.TimeoutAction = j.AskTimeoutAction
	return d
}

func applyIncompleteScriptPolicy(input ReviewInput, d Decision, policy string) Decision {
	if input.ScriptCaptureStatus == "incomplete" && policy == "ask" && d.Action == "allow" {
		d.Action = "ask"
		d.Reason = "脚本快照不完整，需人工确认"
	}
	return d
}

// Keep protocol flags and source labels intact. Dynamic keys cannot be
// silently rewritten, and the human background was masked before clipping.
func redactReviewInput(in ReviewInput, redact func(string) string) (ReviewInput, error) {
	args, err := credential.RedactArguments(in.Arguments, redact)
	if err != nil {
		return ReviewInput{}, err
	}
	in.Arguments = args
	in.WorkingDir = redact(in.WorkingDir)
	in.Tool = redact(in.Tool)
	in.Scripts = append([]ReviewScript(nil), in.Scripts...)
	for i := range in.Scripts {
		f := &in.Scripts[i]
		f.Path, f.Content, f.ReadError = redact(f.Path), redact(f.Content), redact(f.ReadError)
	}
	return in, nil
}

func applyJevEvidencePolicy(in ReviewInput, d Decision) Decision {
	if d.Action != "allow" {
		return d
	}
	switch {
	case d.Incomplete || in.EvidenceTruncated || in.ScriptCaptureStatus == "incomplete" || in.Background != nil && in.Background.Truncated:
		d.Reason = "Jev 审查证据不完整，需人工确认"
	case d.Failure == "invalid_jev_response" || d.Failure == "invalid_verdict":
		d.Reason = "Jev 裁决无效，需人工确认"
	case d.Phase == "local" || d.Failure == "review_unavailable":
		d.Reason = "Jev 本地配置或审查服务不可用，需人工确认"
	default:
		return d
	}
	d.Action = "ask"
	return d
}
