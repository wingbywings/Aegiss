package llmrec

import (
	"context"
	"encoding/json"
	"iter"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
)

type attributionContextKey struct{}

// Attribution binds project/run/worker metadata from the caller context to an
// LLM call recorded by Recorder.
type Attribution struct {
	ProjectID int64
	RunID     int64
	TaskID    string
	Worker    string
}

// WithAttribution attaches explicit recording attribution onto ctx.
func WithAttribution(ctx context.Context, attr Attribution) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	cur := AttributionFrom(ctx)
	if attr.ProjectID > 0 {
		cur.ProjectID = attr.ProjectID
	}
	if attr.RunID > 0 {
		cur.RunID = attr.RunID
	}
	if s := strings.TrimSpace(attr.TaskID); s != "" {
		cur.TaskID = s
	}
	if s := strings.TrimSpace(attr.Worker); s != "" {
		cur.Worker = s
	}
	return context.WithValue(ctx, attributionContextKey{}, cur)
}

// AttributionFrom returns Attribution stored on ctx.
func AttributionFrom(ctx context.Context) Attribution {
	if ctx == nil {
		return Attribution{}
	}
	v, _ := ctx.Value(attributionContextKey{}).(Attribution)
	return v
}

// WithProjectRun attaches projectID and runID to ctx for recording attribution.
func WithProjectRun(ctx context.Context, projectID, runID int64) context.Context {
	return WithAttribution(ctx, Attribution{ProjectID: projectID, RunID: runID})
}

// WithWorker overrides the worker lane label for an LLM call.
func WithWorker(ctx context.Context, worker string) context.Context {
	return WithAttribution(ctx, Attribution{Worker: worker})
}

// RecordEntry holds the normalized and raw wire details of a single LLM call.
type RecordEntry struct {
	ProjectID    int64
	RunID        int64
	SessionID    string
	Worker       string
	ProfileName  string
	Model        string
	LatencyMs    int
	Usage        llm.Usage
	RequestBody  string
	ResponseBody string
	Capture      *Capture
	Err          error
}

// RecordSink persists one recorded LLM call.
type RecordSink func(ctx context.Context, entry RecordEntry)

// Recorder wraps an llm.Provider and invokes sink after every Stream/Complete
// call when enabled() returns true.
type Recorder struct {
	inner           llm.Provider
	model           string
	prof            string
	thinkingType    string
	reasoningEffort string
	enabled         func() bool
	sink            RecordSink
}

// Wrap returns a Provider that captures and records every LLM call when enabled.
// A nil enabled predicate records unconditionally.
func Wrap(inner llm.Provider, model, profName, thinkingType, reasoningEffort string, enabled func() bool, sink RecordSink) *Recorder {
	return &Recorder{
		inner:           inner,
		model:           model,
		prof:            profName,
		thinkingType:    thinkingType,
		reasoningEffort: reasoningEffort,
		enabled:         enabled,
		sink:            sink,
	}
}

// IsWrapped reports whether p (or any direct wrapper) is already a *Recorder.
func IsWrapped(p llm.Provider) bool {
	_, ok := p.(*Recorder)
	return ok
}

func (r *Recorder) isEnabled() bool {
	if r == nil || r.inner == nil {
		return false
	}
	return r.enabled == nil || r.enabled()
}

// Stream implements llm.Provider.
func (r *Recorder) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	if !r.isEnabled() {
		return r.inner.Stream(ctx, req)
	}
	callCtx, capt := ensureCapture(ctx)
	return func(yield func(llm.StreamEvent, error) bool) {
		start := time.Now()
		acc := llm.NewAccumulator()
		var usage llm.Usage
		var streamErr error
		var gotUsage bool

		for ev, err := range r.inner.Stream(callCtx, req) {
			if err != nil {
				streamErr = err
				yield(ev, err)
				break
			}
			acc.Add(ev)
			if ev.Type == llm.SEMessageDelta && (ev.Usage.InputTokens > 0 || ev.Usage.OutputTokens > 0 || ev.Usage.CacheReadTokens > 0 || ev.Usage.CacheWriteTokens > 0) {
				usage = ev.Usage
				gotUsage = true
			} else if ev.Type == llm.SEMessageStart && !gotUsage && (ev.Usage.InputTokens > 0 || ev.Usage.OutputTokens > 0 || ev.Usage.CacheReadTokens > 0 || ev.Usage.CacheWriteTokens > 0) {
				usage = ev.Usage
			}
			if !yield(ev, nil) {
				break
			}
		}

		latencyMs := int(time.Since(start).Milliseconds())
		msg := acc.Message()
		if !gotUsage {
			// Preserve start usage if delta omitted it.
			_ = gotUsage
		}
		r.emit(callCtx, req, msg, usage, latencyMs, capt, streamErr)
	}
}

// Complete implements llm.Provider.
func (r *Recorder) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	if !r.isEnabled() {
		return r.inner.Complete(ctx, req)
	}
	callCtx, capt := ensureCapture(ctx)
	start := time.Now()
	msg, stopReason, usage, err := r.inner.Complete(callCtx, req)
	latencyMs := int(time.Since(start).Milliseconds())
	r.emit(callCtx, req, msg, usage, latencyMs, capt, err)
	return msg, stopReason, usage, err
}

func ensureCapture(ctx context.Context) (context.Context, *Capture) {
	if capt := CaptureFrom(ctx); capt != nil {
		return ctx, capt
	}
	return NewCapture(ctx)
}

func (r *Recorder) emit(ctx context.Context, req llm.CompletionRequest, msg llm.Message, usage llm.Usage, latencyMs int, capt *Capture, callErr error) {
	if r.sink == nil {
		return
	}
	sid := transcript.SessionIDFrom(ctx)
	attr := AttributionFrom(ctx)
	_, parsedWorker := ParseSession(sid)
	worker := attr.Worker
	if worker == "" {
		worker = parsedWorker
	}
	modelName := strings.TrimSpace(r.model)
	if modelName == "" {
		modelName = strings.TrimSpace(r.prof)
	}
	reqBytes, _ := json.Marshal(struct {
		llm.CompletionRequest
		ThinkingType    string `json:"thinking_type,omitempty"`
		ReasoningEffort string `json:"reasoning_effort,omitempty"`
	}{
		CompletionRequest: req,
		ThinkingType:      r.thinkingType,
		ReasoningEffort:   r.reasoningEffort,
	})
	respBytes, _ := json.Marshal(msg)
	r.sink(ctx, RecordEntry{
		ProjectID:    attr.ProjectID,
		RunID:        attr.RunID,
		SessionID:    sid,
		Worker:       worker,
		ProfileName:  r.prof,
		Model:        modelName,
		LatencyMs:    latencyMs,
		Usage:        usage,
		RequestBody:  string(reqBytes),
		ResponseBody: string(respBytes),
		Capture:      capt,
		Err:          callErr,
	})
}

// ParseSession extracts task/exploration id and worker role from transcript
// session ids such as "exp12-planner", "exp12-worker-i3", or "conv-5".
func ParseSession(s string) (taskID, worker string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	if strings.HasPrefix(s, "conv-") {
		return strings.TrimPrefix(s, "conv-"), "chat"
	}
	if strings.HasPrefix(s, "exp") {
		rest := strings.TrimPrefix(s, "exp")
		idx := strings.IndexByte(rest, '-')
		if idx <= 0 {
			return "", ""
		}
		if _, err := strconv.ParseInt(rest[:idx], 10, 64); err != nil {
			return "", ""
		}
		idPart := rest[:idx]
		tail := rest[idx+1:]
		if strings.HasPrefix(tail, "worker-") {
			return idPart, "worker"
		}
		return idPart, tail
	}
	return "", ""
}
