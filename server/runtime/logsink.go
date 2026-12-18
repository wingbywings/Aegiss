package runtimeapi

import (
	"context"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

type LogLine struct {
	Seq   int64  `json:"seq"`
	DBID  int64  `json:"db_id,omitempty"`
	TS    string `json:"ts"`
	Level string `json:"level"`
	Tag   string `json:"tag"`
	Text  string `json:"text"`
}

type logDBWrite struct {
	seq int64
	ll  LogLine
}

type LogSink struct {
	mu     sync.Mutex
	ring   []LogLine
	cap    int
	seq    int64
	subs   map[chan LogLine]struct{}
	out    io.Writer
	dbOnce sync.Once
	dbCh   chan logDBWrite
}

var appLogSink = &LogSink{
	cap:  3000,
	subs: map[chan LogLine]struct{}{},
	out:  os.Stderr,
}

// StartLogCapture tees the standard Go logger into the ring buffer + SSE stream.
func StartLogCapture() { log.SetOutput(appLogSink) }

// AttachLogDB connects the ring buffer to PostgreSQL persistence once.
func AttachLogDB(ctx context.Context, store *db.AegissStore) { appLogSink.AttachDB(ctx, store) }

func (s *LogSink) AttachDB(ctx context.Context, store *db.AegissStore) {
	if store == nil {
		return
	}
	s.dbOnce.Do(func() {
		ch := make(chan logDBWrite, 1000)
		s.mu.Lock()
		s.dbCh = ch
		s.mu.Unlock()

		if rows, err := store.RecentServerLogs(ctx, 100); err == nil && len(rows) > 0 {
			s.mu.Lock()
			restored := make([]LogLine, 0, len(rows))
			for _, r := range rows {
				s.seq++
				restored = append(restored, LogLine{
					Seq:   s.seq,
					DBID:  r.ID,
					TS:    r.CreatedAt.Format(time.RFC3339),
					Level: r.Level,
					Tag:   r.Tag,
					Text:  r.Text,
				})
			}
			s.ring = append(restored, s.ring...)
			if len(s.ring) > s.cap {
				s.ring = s.ring[len(s.ring)-s.cap:]
			}
			s.mu.Unlock()
		}

		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case req, ok := <-ch:
					if !ok {
						return
					}
					wctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					id, err := store.InsertServerLog(wctx, req.ll.Level, req.ll.Tag, req.ll.Text)
					cancel()
					if err != nil {
						continue
					}
					s.mu.Lock()
					for i := range s.ring {
						if s.ring[i].Seq == req.seq {
							s.ring[i].DBID = id
							break
						}
					}
					s.mu.Unlock()
				}
			}
		}()
	})
}

func (s *LogSink) Write(p []byte) (int, error) {
	n, _ := s.out.Write(p)
	raw := strings.TrimRight(string(p), "\r\n")
	if raw == "" {
		return n, nil
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		ll := parseLogLine(line)
		s.mu.Lock()
		s.seq++
		ll.Seq = s.seq
		s.ring = append(s.ring, ll)
		if len(s.ring) > s.cap {
			s.ring = s.ring[len(s.ring)-s.cap:]
		}
		ch := s.dbCh
		subs := make([]chan LogLine, 0, len(s.subs))
		for c := range s.subs {
			subs = append(subs, c)
		}
		s.mu.Unlock()

		if ch != nil {
			select {
			case ch <- logDBWrite{seq: ll.Seq, ll: ll}:
			default:
			}
		}
		for _, c := range subs {
			select {
			case c <- ll:
			default:
			}
		}
	}
	return n, nil
}

func (s *LogSink) Recent(limit int) []LogLine {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > len(s.ring) {
		limit = len(s.ring)
	}
	out := make([]LogLine, limit)
	copy(out, s.ring[len(s.ring)-limit:])
	return out
}

func (s *LogSink) Subscribe() (<-chan LogLine, func()) {
	ch := make(chan LogLine, 128)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.subs, ch)
			bclose := ch
			s.mu.Unlock()
			close(bclose)
		})
	}
}

func parseLogLine(line string) LogLine {
	ll := LogLine{
		TS:    time.Now().Format(time.RFC3339),
		Level: "info",
		Text:  line,
	}
	// Strip standard Go log prefix "YYYY/MM/DD HH:MM:SS " if present.
	rest := line
	if len(line) > 20 && line[4] == '/' && line[7] == '/' && line[10] == ' ' {
		rest = strings.TrimSpace(line[20:])
		ll.Text = rest
	}
	if strings.HasPrefix(rest, "[") {
		if idx := strings.Index(rest, "]"); idx > 1 && idx < 32 {
			ll.Tag = rest[1:idx]
		}
	}
	low := strings.ToLower(rest)
	switch {
	case strings.Contains(low, "error") || strings.Contains(low, "failed"):
		ll.Level = "error"
	case strings.Contains(low, "warning") || strings.Contains(low, "warn"):
		ll.Level = "warn"
	}
	return ll
}
