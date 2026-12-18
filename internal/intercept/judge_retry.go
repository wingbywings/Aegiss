package intercept

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

const (
	MaxJudgeRetryCount          = 20
	MaxJudgeRetryIntervalMS     = 3600_000
	defaultJudgeRetryIntervalMS = 1000
)

// ValidateRetry rejects invalid settings before any judge configuration is saved.
func (c JudgeConfig) ValidateRetry() error {
	if c.RetryCount < 0 || c.RetryCount > MaxJudgeRetryCount {
		return fmt.Errorf("retry_count 必须在 0 到 %d 之间", MaxJudgeRetryCount)
	}
	if c.RetryIntervalMS < 0 || c.RetryIntervalMS > MaxJudgeRetryIntervalMS {
		return fmt.Errorf("retry_interval_ms 必须在 0 到 %d 之间", MaxJudgeRetryIntervalMS)
	}
	return nil
}

// reviewWithRetry retries failed classifications, including invalid verdicts.
// The captured input stays identical across attempts. A valid deny/ask verdict
// is final, and parent cancellation interrupts both requests and the retry wait.
// Provider-level connection/empty-response retries still run within each attempt.
func reviewWithRetry(ctx context.Context, cfg JudgeConfig, rv Reviewer, input ReviewInput, observers ...func(int, time.Time, Decision)) (out Decision, err error) {
	var inTokens, outTokens, attempts int
	defer func() { out.InputTokens, out.OutputTokens, out.Attempts = inTokens, outTokens, attempts }()
	for attempt := 0; attempt <= cfg.RetryCount; attempt++ {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if attempt > 0 && cfg.RetryIntervalMS > 0 {
			timer := time.NewTimer(time.Duration(cfg.RetryIntervalMS) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return out, ctx.Err()
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		attemptCtx := ctx
		cancel := func() {}
		if cfg.TimeoutSeconds > 0 {
			attemptCtx, cancel = context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
		}
		started := time.Now()
		out, err = rv(attemptCtx, cfg, input)
		if out.Phase == "preview" {
			cancel()
			return out, err
		}
		attempts++
		inTokens += out.InputTokens
		outTokens += out.OutputTokens
		if attemptCtx.Err() != nil {
			err = attemptCtx.Err()
		}
		cancel()
		if err == nil && out.Action != "allow" && out.Action != "ask" && out.Action != "deny" {
			err = fmt.Errorf("模型输出无法解析")
			out.Failure = "invalid_verdict"
		}
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			out.Failure = "timeout"
		case errors.Is(err, context.Canceled):
			out.Failure = "canceled"
		case err != nil && out.Failure == "":
			out.Failure = "provider_error"
		}
		for _, observe := range observers {
			observe(attempts, started, out)
		}
		if err == nil || out.Phase == "local" {
			return out, err
		}
	}
	return out, err
}

// Persist each try before retrying, even if execution has since been canceled.
func (c *Coordinator) observeReview(ctx context.Context, id string, j JudgeConfig) func(int, time.Time, Decision) {
	info := ContextInfoFrom(ctx)
	return func(n int, start time.Time, d Decision) {
		reviewer := "pool"
		if j.Jev {
			reviewer = "jev:" + j.JevID
			if j.JevID == "" {
				reviewer = "jev:environment"
			}
		} else if j.ProfileID > 0 {
			reviewer = fmt.Sprintf("profile:%d", j.ProfileID)
		}
		status := "ok"
		if d.Failure != "" {
			status = "error"
		}
		phase := d.Phase
		if phase == "" {
			phase = "provider"
		}
		a := db.JudgeAttempt{Phase: phase, ReviewID: id, Number: n, Project: info.ProjectID, Exploration: info.ExplorationID, Conversation: info.ConversationID,
			Reviewer: reviewer, Revision: d.JevRevision, Model: d.ModelName, Status: status, Failure: d.Failure,
			Latency: time.Since(start).Milliseconds(), Input: d.InputTokens, Output: d.OutputTokens, CacheRead: d.CacheRead, CacheWrite: d.CacheWrite,
			RequestDigest: d.RequestDigest, CreatedAt: start}
		if c.simulation != nil {
			c.simulation(a)
			return
		}
		write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := c.store.RecordJudgeAttempt(write, a); err != nil {
			log.Printf("approval usage %s/%d: %v", id, n, err)
		}
	}
}
