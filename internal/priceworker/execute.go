package priceworker

import (
	"context"
	"errors"
	"iter"
	"os"
	"sync/atomic"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/modelprovider"
)

// One pinned Worker model, one physical request. No pool fallback, SDK retry,
// tool execution, inherited transcript or domain context in either arm.
type session struct {
	provider llm.Provider
	prompt   string
	result   *Result
	started  atomic.Bool
}

func (s *session) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("stream unavailable"))
	}
}
func (s *session) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	// Norma may prepend a date reminder. Only reconstruct the approved final user message.
	if len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Text() != s.prompt || len(req.Tools) != 0 || !s.started.CompareAndSwap(false, true) {
		return llm.Message{}, "", llm.Usage{}, errors.New("outside approved comparison request")
	}
	var sent atomic.Bool
	ctx = modelprovider.WithAttemptHook(ctx, func() error {
		if !sent.CompareAndSwap(false, true) {
			return errors.New("comparison request budget exhausted")
		}
		return nil
	})
	s.result.Calls = 1
	msg, stop, usage, err := s.provider.Complete(ctx, llm.CompletionRequest{System: []string{System}, Messages: []llm.Message{llm.UserText(s.prompt)}, MaxTokens: MaxOutput, Thinking: "disabled"})
	s.result.Usage = usage
	if err != nil || len(msg.Content) != 1 || msg.Content[0].Type != llm.BlockText || usage.OutputTokens > MaxOutput || stop == "max_tokens" || stop == "length" {
		return llm.Message{}, "", usage, errors.New("comparison model did not return one complete text result")
	}
	return msg, stop, usage, nil
}

func Run(ctx context.Context, job Job, bin string, provider llm.Provider, r *Result) (string, error) {
	if err := job.Validate(); err != nil {
		return "", err
	}
	root, err := os.MkdirTemp("", "aegiss-comparison-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(root)
	s := &session{provider: provider, prompt: job.Prompt(), result: r}
	if job.Backend == Claude {
		return s.claude(ctx, bin, root)
	}
	// Run the native Worker harness with an explicitly empty tool registry.
	text, reason, err := agentrt.CaptureRun(ctx, agentcore.Options{Provider: s, SystemPrompt: []string{System}, Tools: []tool.CoreTool{}, DisableBackgroundTasks: true, WorkingDir: root, MaxTurns: 1, MaxTokens: MaxOutput, NonStreaming: true}, s.prompt, func(db.Activity) {})
	if err != nil || reason != harness.ReasonCompleted {
		return "", errors.New("native comparison did not complete")
	}
	return text, nil
}
