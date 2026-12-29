package arbfeed

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type instruments struct{ ticker, yes, no string }

// Validate a whole binary pair before advancing the cursor. An explicit empty
// asks array clears liquidity. A missing or null array isn't a snapshot.
func validate(s Snapshot) (instruments, error) {
	var ids instruments
	if s.Sequence <= 0 || len(s.Books) != 4 {
		return ids, errors.New("expected a positive sequence and four books")
	}
	seen := map[string]bool{}
	for _, b := range s.Books {
		key := b.Venue + "/" + b.Outcome
		if seen[key] || (b.Outcome != "yes" && b.Outcome != "no") || b.At.IsZero() || b.Asks == nil {
			return ids, errors.New("duplicate or incomplete book")
		}
		seen[key] = true
		switch b.Venue {
		case "kalshi":
			if !tickerID.MatchString(b.Instrument) || (ids.ticker != "" && ids.ticker != b.Instrument) {
				return ids, errors.New("inconsistent Kalshi instrument")
			}
			ids.ticker = b.Instrument
		case "polymarket":
			if !tokenID.MatchString(b.Instrument) {
				return ids, errors.New("invalid Polymarket instrument")
			}
			if b.Outcome == "yes" {
				ids.yes = b.Instrument
			} else {
				ids.no = b.Instrument
			}
		default:
			return ids, errors.New("unknown venue")
		}
		if err := normalize(b.Asks); err != nil {
			return ids, err
		}
	}
	if ids.yes == ids.no {
		return ids, errors.New("duplicate tokens")
	}
	return ids, nil
}

type cursor struct {
	last int64
	pair instruments
}

const maxFrame = 2 << 20

// readConnection returns nil on a transient interruption. A new connection
// begins with a full snapshot, so it can rebase across a gap without retaining
// a single level of stale depth. Duplicate sequence numbers are never emitted.
func (c *cursor) readConnection(ctx context.Context, client *http.Client, endpoint string, idle time.Duration, consume func(Snapshot) error) error {
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return errors.New("invalid snapshot URL")
	}
	req.Header.Set("Accept", "application/x-ndjson")
	req.Header.Set("Cache-Control", "no-cache")
	if c.last > 0 {
		req.Header.Set("Last-Event-ID", fmt.Sprint(c.last))
	}
	timer := time.AfterFunc(idle, cancel)
	defer timer.Stop()
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode >= 500 || resp.StatusCode == 408 || resp.StatusCode == 429 {
			return nil
		}
		return fmt.Errorf("snapshot endpoint HTTP %d", resp.StatusCode)
	}
	reader := bufio.NewReaderSize(resp.Body, 64<<10)
	var line bytes.Buffer
	first := true
	for {
		part, err := reader.ReadSlice('\n')
		if line.Len()+len(part) > maxFrame {
			return errors.New("snapshot exceeds 2 MiB")
		}
		line.Write(part)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		// EOF without a newline may be a torn write. Never publish a partial frame.
		if err != nil {
			return nil
		}
		raw := bytes.TrimSpace(line.Bytes())
		line.Reset()
		if len(raw) == 0 {
			continue
		}
		var s Snapshot
		if json.Unmarshal(raw, &s) != nil {
			return errors.New("invalid snapshot JSON")
		}
		pair, err := validate(s)
		if err != nil {
			return err
		}
		if c.last != 0 && c.pair != pair {
			return errors.New("snapshot instrument mapping changed")
		}
		if s.Sequence <= c.last {
			continue
		}
		if !first && s.Sequence != c.last+1 {
			return nil
		}
		if !timer.Stop() || requestCtx.Err() != nil {
			return nil
		}
		seq := s.Sequence
		if err := consume(s); err != nil {
			return err
		}
		first = false
		c.last = seq
		c.pair = pair
		timer.Reset(idle)
	}
}

// Stream consumes newline-terminated, complete four-leg snapshots from a
// dedicated pair feed. On reconnect the gateway can resume via Last-Event-ID
// or send a newer full frame. Cancellation and consumer errors stop retries.
func Stream(ctx context.Context, endpoint string, consume func(Snapshot) error) error {
	return stream(ctx, publicClient, endpoint, consume, 250*time.Millisecond, 30*time.Second)
}

func stream(ctx context.Context, client *http.Client, endpoint string, consume func(Snapshot) error, wait, idle time.Duration) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || consume == nil {
		return errors.New("invalid public snapshot endpoint or consumer")
	}
	loopback := net.ParseIP(u.Hostname()).IsLoopback() || strings.EqualFold(u.Hostname(), "localhost")
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return errors.New("snapshot stream requires HTTPS or loopback HTTP")
	}
	var c cursor
	delay := wait
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		previous := c.last
		err := c.readConnection(ctx, client, endpoint, idle, consume)
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if previous != c.last {
			delay = wait
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
			delay = min(delay*2, 10*time.Second)
		}
	}
}
