package runtimeapi

import (
	"sync"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/sidequestion"
)

// GlobalEvent represents a high-level status change pushed over /api/v1/events/stream.
type GlobalEvent struct {
	ProjectID      int64  `json:"project_id,string,omitempty"`
	Type           string `json:"type"`
	ExplorationID  int64  `json:"exploration_id,omitempty"`
	ConversationID int64  `json:"conversation_id,omitempty"`
	Status         string `json:"status,omitempty"`
	Summary        string `json:"summary,omitempty"`
}

// StreamStatus describes a status/graph update pushed on an exploration or conversation SSE stream.
type StreamStatus struct {
	Status  string `json:"status"`
	Summary string `json:"summary,omitempty"`
	Running bool   `json:"running,omitempty"`
}

// Broadcaster fans live activities, side-question tokens, and global status
// notifications out to active SSE subscribers without DB polling.
type Broadcaster struct {
	mu         sync.Mutex
	subs       map[string]map[chan db.Activity]struct{}
	statusSubs map[string]map[chan StreamStatus]struct{}
	sideSubs   map[string]map[chan sidequestion.Exchange]struct{}
	globalSubs map[chan GlobalEvent]struct{}
}

func NewBroadcaster() *Broadcaster {
	return &Broadcaster{
		subs:       map[string]map[chan db.Activity]struct{}{},
		statusSubs: map[string]map[chan StreamStatus]struct{}{},
		sideSubs:   map[string]map[chan sidequestion.Exchange]struct{}{},
		globalSubs: map[chan GlobalEvent]struct{}{},
	}
}

func (b *Broadcaster) Subscribe(key string) (<-chan db.Activity, func()) {
	ch := make(chan db.Activity, 256)
	b.mu.Lock()
	if b.subs[key] == nil {
		b.subs[key] = map[chan db.Activity]struct{}{}
	}
	b.subs[key][ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			if m := b.subs[key]; m != nil {
				delete(m, ch)
				if len(m) == 0 {
					delete(b.subs, key)
				}
			}
			b.mu.Unlock()
			close(ch)
		})
	}
}

func (b *Broadcaster) Publish(key string, a db.Activity) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs[key] {
		select {
		case ch <- a:
		default:
		}
	}
}

func (b *Broadcaster) SubscribeStatus(key string) (<-chan StreamStatus, func()) {
	ch := make(chan StreamStatus, 64)
	b.mu.Lock()
	if b.statusSubs[key] == nil {
		b.statusSubs[key] = map[chan StreamStatus]struct{}{}
	}
	b.statusSubs[key][ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			if m := b.statusSubs[key]; m != nil {
				delete(m, ch)
				if len(m) == 0 {
					delete(b.statusSubs, key)
				}
			}
			b.mu.Unlock()
			close(ch)
		})
	}
}

func (b *Broadcaster) PublishStatus(key string, st StreamStatus) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.statusSubs[key] {
		select {
		case ch <- st:
		default:
		}
	}
}

func (b *Broadcaster) SubscribeSide(sessionKey string) (<-chan sidequestion.Exchange, func()) {
	ch := make(chan sidequestion.Exchange, 128)
	b.mu.Lock()
	if b.sideSubs[sessionKey] == nil {
		b.sideSubs[sessionKey] = map[chan sidequestion.Exchange]struct{}{}
	}
	b.sideSubs[sessionKey][ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			if m := b.sideSubs[sessionKey]; m != nil {
				delete(m, ch)
				if len(m) == 0 {
					delete(b.sideSubs, sessionKey)
				}
			}
			b.mu.Unlock()
			close(ch)
		})
	}
}

func (b *Broadcaster) PublishSide(sessionKey string, ex sidequestion.Exchange) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.sideSubs[sessionKey] {
		select {
		case ch <- ex:
		default:
		}
	}
}

func (b *Broadcaster) SubscribeGlobal() (<-chan GlobalEvent, func()) {
	ch := make(chan GlobalEvent, 128)
	b.mu.Lock()
	b.globalSubs[ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.globalSubs, ch)
			b.mu.Unlock()
			close(ch)
		})
	}
}

func (b *Broadcaster) PublishGlobal(ev GlobalEvent) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.globalSubs {
		select {
		case ch <- ev:
		default:
		}
	}
}
