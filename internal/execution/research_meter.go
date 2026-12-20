package execution

import (
	"context"
	"encoding/json"
	"iter"
	"log"
	"sync"
	"time"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/modelprovider"
)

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
// Serialized request bytes bound ordinary text more conservatively than the
// routing heuristic. Keep the requested output ceiling inside the reservation.
func (m meteredMember) begin(ctx context.Context, r *llm.CompletionRequest) (context.Context, func(llm.Usage), error) {
	meter, ok := ctx.Value(meterKey{}).(periodMeter)
	if !ok {
		return ctx, func(llm.Usage) {}, nil
	}
	if r.MaxTokens <= 0 {
		r.MaxTokens = 4096
	}
	b, err := json.Marshal(r)
	if err != nil {
		return ctx, nil, admissionError{err}
	}
	var id int64
	var mu sync.Mutex
	settle := func(u llm.Usage) {
		if id == 0 {
			return
		}
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := meter.store.SettleResearchCall(finish, id, int64(u.InputTokens)+int64(u.CacheReadTokens)+int64(u.CacheWriteTokens), int64(u.OutputTokens)); err != nil {
			log.Printf("[research] charge %d settlement: %v", id, err)
		}
		id = 0
	}
	reserve := func() error {
		id, err = meter.store.ReserveResearchCall(ctx, meter.task, m.model, m.price, int64(len(b)+512), int64(r.MaxTokens), meter.final)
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
		settle(llm.Usage{})
		return reserve()
	})
	return ctx, func(u llm.Usage) { mu.Lock(); defer mu.Unlock(); settle(u) }, nil
}

func (m meteredMember) Complete(ctx context.Context, r llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	ctx, finish, err := m.begin(ctx, &r)
	if err != nil {
		return llm.Message{}, "", llm.Usage{}, err
	}
	msg, reason, u, err := m.Provider.Complete(ctx, r)
	finish(u)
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
		defer func() {
			if !gotDelta {
				u = llm.Usage{}
			}
			finish(u)
		}()
		for ev, e := range m.Provider.Stream(ctx, r) {
			if ev.Type == llm.SEMessageStart || ev.Type == llm.SEMessageDelta {
				v := ev.Usage
				if v.InputTokens > 0 {
					u.InputTokens = v.InputTokens
				}
				if v.OutputTokens > 0 {
					u.OutputTokens = v.OutputTokens
					gotDelta = true
				}
				if v.CacheReadTokens > 0 {
					u.CacheReadTokens = v.CacheReadTokens
				}
				if v.CacheWriteTokens > 0 {
					u.CacheWriteTokens = v.CacheWriteTokens
				}
			}
			if !yield(ev, e) {
				return
			}
		}
	}
}
