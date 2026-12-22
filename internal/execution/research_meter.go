package execution

import (
	"context"
	"encoding/json"
	"iter"
	"log"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/modelprovider"
)

func estimateTextTokens(s string) int64 {
	var ascii, nonASCII int64
	for _, r := range s {
		if r < utf8.RuneSelf {
			ascii++
		} else {
			nonASCII++
		}
	}
	return (ascii+3)/4 + (nonASCII*3+1)/2
}

func estimateRequestInputTokens(reqJSON []byte) int64 {
	return max(estimateTextTokens(string(reqJSON))+64, 1)
}

func estimateMessageOutputTokens(msg llm.Message) int64 {
	var b strings.Builder
	for _, blk := range msg.Content {
		if blk.Text != "" {
			b.WriteString(blk.Text)
		}
		if blk.Thinking != "" {
			b.WriteString(blk.Thinking)
		}
		if blk.Name != "" {
			b.WriteString(blk.Name)
		}
		if len(blk.Input) > 0 {
			b.Write(blk.Input)
		}
	}
	return max(estimateTextTokens(b.String()), 1)
}

type meterKey struct{}
type periodMeter struct {
	store *db.AegissStore
	task  int64
	final bool
	stop  func(error)
}

func WithResearchMeter(ctx context.Context, s *db.AegissStore, task int64, final bool, stop func(error)) context.Context {
	return context.WithValue(ctx, meterKey{}, periodMeter{s, task, final, stop})
}

type meteredMember struct {
	llm.Provider
	model string
	price db.ModelPricing
}
type admissionError struct{ error }

func (admissionError) LocalAdmissionDenied() {}
func (e admissionError) Unwrap() error       { return e.error }

// Attach below the failover pool, so each selected model has its own pricing.
// Estimate input tokens with UTF-8 awareness instead of raw byte length so CJK
// JSON payloads are not over-reserved. Keep the requested output ceiling inside
// the reservation. When a provider succeeds without reporting input_tokens (or
// output_tokens), fall back to the local estimate so reservations settle cleanly.
func (m meteredMember) begin(ctx context.Context, r *llm.CompletionRequest) (context.Context, func(llm.Usage, bool, int64), error) {
	meter, ok := ctx.Value(meterKey{}).(periodMeter)
	if !ok {
		return ctx, func(llm.Usage, bool, int64) {}, nil
	}
	if r.MaxTokens <= 0 {
		r.MaxTokens = 4096
	}
	b, err := json.Marshal(r)
	if err != nil {
		return ctx, nil, admissionError{err}
	}
	estInput := estimateRequestInputTokens(b)
	var id int64
	var mu sync.Mutex
	settle := func(u llm.Usage, ok bool, estOutput int64) {
		if id == 0 {
			return
		}
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var in, out int64
		if ok {
			in = int64(u.InputTokens) + int64(u.CacheReadTokens) + int64(u.CacheWriteTokens)
			if in <= 0 {
				in = max(estInput, 1)
			}
			out = int64(u.OutputTokens)
			if out <= 0 {
				out = max(estOutput, 1)
			}
		}
		if err := meter.store.SettleResearchCall(finish, id, in, out); err != nil {
			log.Printf("[research] charge %d settlement: %v", id, err)
		}
		id = 0
	}
	reserve := func() error {
		id, err = meter.store.ReserveResearchCall(ctx, meter.task, m.model, m.price, estInput, int64(r.MaxTokens), meter.final)
		if err != nil {
			if ctx.Err() == nil && meter.stop != nil {
				meter.stop(err)
			}
			return admissionError{err}
		}
		return nil
	}
	if err := reserve(); err != nil {
		return ctx, nil, err
	}
	first := true
	ctx = modelprovider.WithAttemptHook(ctx, func() error {
		mu.Lock()
		defer mu.Unlock()
		if first {
			first = false
			return nil
		}
		if err != nil {
			return admissionError{err}
		}
		settle(llm.Usage{}, false, 0)
		return reserve()
	})
	return ctx, func(u llm.Usage, ok bool, estOutput int64) { mu.Lock(); defer mu.Unlock(); settle(u, ok, estOutput) }, nil
}

func (m meteredMember) Complete(ctx context.Context, r llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	ctx, finish, err := m.begin(ctx, &r)
	if err != nil {
		return llm.Message{}, "", llm.Usage{}, err
	}
	msg, reason, u, err := m.Provider.Complete(ctx, r)
	if err == nil {
		finish(u, true, estimateMessageOutputTokens(msg))
	} else {
		finish(llm.Usage{}, false, 0)
	}
	return msg, reason, u, err
}

func (m meteredMember) Stream(ctx context.Context, r llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		ctx, finish, err := m.begin(ctx, &r)
		if err != nil {
			yield(llm.StreamEvent{}, err)
			return
		}
		var u llm.Usage
		var gotDelta bool
		var hasResponse bool
		var streamErr error
		var outBuf strings.Builder
		defer func() {
			if !gotDelta {
				u = llm.Usage{}
			}
			if streamErr == nil && hasResponse {
				finish(u, true, max(estimateTextTokens(outBuf.String()), 1))
			} else {
				finish(llm.Usage{}, false, 0)
			}
		}()
		for ev, e := range m.Provider.Stream(ctx, r) {
			if e != nil {
				streamErr = e
			}
			switch ev.Type {
			case llm.SETextDelta, llm.SEThinkingDelta, llm.SEToolInputJSON:
				if ev.Text != "" {
					outBuf.WriteString(ev.Text)
					hasResponse = true
				}
			case llm.SEToolUseStart:
				if ev.ToolName != "" {
					outBuf.WriteString(ev.ToolName)
					hasResponse = true
				}
			case llm.SEMessageStop:
				hasResponse = true
			case llm.SEMessageStart, llm.SEMessageDelta:
				v := ev.Usage
				if v.InputTokens > 0 {
					u.InputTokens = v.InputTokens
				}
				if v.OutputTokens > 0 {
					u.OutputTokens = v.OutputTokens
					gotDelta = true
					hasResponse = true
				}
				if v.CacheReadTokens > 0 {
					u.CacheReadTokens = v.CacheReadTokens
				}
				if v.CacheWriteTokens > 0 {
					u.CacheWriteTokens = v.CacheWriteTokens
				}
				if ev.Type == llm.SEMessageDelta && ev.StopReason != "" {
					hasResponse = true
				}
			}
			if !yield(ev, e) {
				return
			}
		}
	}
}
