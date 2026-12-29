// Package monitor sends bounded opportunity reports without holding a trading account.
package monitor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/wingbywings/Aegiss/internal/arbitrage"
)

const Topic = "opportunity.v1"

type Envelope struct {
	Schema     int                   `json:"schema"`
	Topic      string                `json:"topic"`
	EventID    string                `json:"event_id"`
	ObservedAt time.Time             `json:"observed_at"`
	ExpiresAt  time.Time             `json:"expires_at"`
	Payload    arbitrage.Opportunity `json:"payload"`
}

func Report(o arbitrage.Opportunity) Envelope {
	data, _ := json.Marshal(o)
	return Envelope{Schema: 1, Topic: Topic, EventID: fmt.Sprintf("%x", sha256.Sum256(data)), ObservedAt: o.ObservedAt, ExpiresAt: o.ExpiresAt, Payload: o}
}

var eventPath = regexp.MustCompile(`^/api/v1/extensions/[1-9][0-9]*/events$`)

type Publisher struct {
	url, token string
	client     *http.Client
}

func NewPublisher(endpoint, token string) (*Publisher, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || !eventPath.MatchString(u.EscapedPath()) || token == "" {
		return nil, errors.New("invalid event destination or missing token")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return nil, errors.New("HTTPS required outside loopback")
	}
	return &Publisher{endpoint, token, &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Keep the exact original body across retries. Never refresh the expiry.
func (p *Publisher) Send(ctx context.Context, e Envelope) error {
	ctx, cancel := context.WithDeadline(ctx, e.ExpiresAt)
	defer cancel()
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	for i := range 3 {
		if err = ctx.Err(); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, "POST", p.url, bytes.NewReader(b))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+p.token)
		res, err := p.client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
			res.Body.Close()
			if res.StatusCode == 200 || res.StatusCode == 202 {
				return nil
			}
			if res.StatusCode < 500 {
				return fmt.Errorf("event rejected: HTTP %d", res.StatusCode)
			}
		}
		if i != 2 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After((100 << i) * time.Millisecond):
			}
		}
	}
	return errors.New("event delivery failed")
}
