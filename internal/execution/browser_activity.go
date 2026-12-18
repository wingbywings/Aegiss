package execution

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/report"
	"github.com/wingbywings/Aegiss/internal/resource"
)

// Never project browser input, query strings, fragments or untrusted error text.
var sensitiveSegment = regexp.MustCompile("(?i)^(token|auth|oauth|reset|invite|secret|key|password|verify|session|access_token|signature)$|[a-zA-Z0-9_-]{32,}|[^a-zA-Z0-9._~-]")

func (a browserCommand) target(redact func(string) string) string {
	switch a.Command {
	case "open", "goto":
		if !resource.PublicBrowserURL(a.URL) {
			return ""
		}
		u, err := url.Parse(a.URL)
		if err != nil {
			return ""
		}
		parts := strings.Split(redact(u.Path), "/")
		for i, part := range parts {
			if sensitiveSegment.MatchString(part) {
				parts = append(parts[:i], "…")
				break
			}
		}
		return TurnExcerpt("https://"+u.Host+strings.Join(parts, "/"), redact)
	case "press":
		if slices.Contains(browserKeys, a.Value) {
			return a.Value
		}
	default:
		if browserRef.MatchString(a.Ref) {
			return a.Ref
		}
	}
	return ""
}

type browserMetrics struct {
	Requests int    `json:"requests"`
	Bytes    int64  `json:"bytes"`
	Elapsed  int64  `json:"ms"`
	Code     string `json:"code,omitempty"`
	Exit     *int   `json:"exit,omitempty"`
	Retry    bool   `json:"retry,omitempty"`
}

type browserStats struct {
	mu   sync.Mutex
	data browserMetrics
}

func (s *browserStats) count(n int64, request bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if request {
		s.data.Requests++
	}
	s.data.Bytes += n
}

func (s *browserStats) fail(code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Code == "" {
		s.data.Code = code
	}
	return ErrBrowserSnapshot
}

func (c *cliSession) streamFailure() error {
	err := c.out.Err()
	var exit *exec.ExitError
	switch {
	case errors.Is(c.ctx.Err(), context.DeadlineExceeded):
		return c.stats.fail("session_timeout")
	case errors.As(err, &exit):
		status := exit.ExitCode()
		c.stats.mu.Lock()
		c.stats.data.Exit = &status
		c.stats.mu.Unlock()
		switch status {
		case 20:
			return c.stats.fail("launch_failed")
		case 21:
			return c.stats.fail("launch_timeout")
		case 22:
			return c.stats.fail("snapshot_failed")
		case 23:
			return c.stats.fail("snapshot_timeout")
		}
		return c.stats.fail("container_exit")
	case err != nil && c.ctx.Err() == nil:
		return c.stats.fail("stream_error")
	default:
		return c.stats.fail("stream_closed")
	}
}

func (c *cliSession) metrics(start time.Time, obs *browserObservation, err error) browserMetrics {
	c.stats.mu.Lock()
	m := c.stats.data
	c.stats.mu.Unlock()
	m.Elapsed = time.Since(start).Milliseconds()
	switch {
	case errors.Is(err, resource.ErrBrowserSite):
		m.Code = "scope_denied"
	case err != nil && m.Code == "":
		if errors.Is(c.ctx.Err(), context.DeadlineExceeded) {
			m.Code = "session_timeout"
		} else {
			m.Code = "session_closed"
		}
	case err == nil && obs != nil:
		m.Code = obs.Notice
		if obs.Failed && m.Code == "" {
			m.Code = "action_failed"
		}
	}
	return m
}

func (m browserMetrics) reference(command string) string {
	raw, _ := json.Marshal(m)
	return command + " " + string(raw)
}

// Only stateless public navigations can be safely replayed in a fresh session.
func (m browserMetrics) canRetry(action browserCommand) bool {
	if action.Command != "open" && action.Command != "goto" || !resource.PublicBrowserURL(action.URL) {
		return false
	}
	switch m.Code {
	case "request_limit", "byte_limit", "action_timeout", "session_timeout", "session_closed", "stream_closed", "stream_error", "container_exit", "write_failed", "network_error", "command_timeout", "command_failed", "action_failed",
		"launch_failed", "launch_timeout", "snapshot_failed", "snapshot_timeout":
		return true
	}
	return false
}

// A page already extracted in this planning round is available in research_context.
// Give the worker explicitly assigned its URL priority over generic research goals.
type pageOwners struct {
	mu       sync.Mutex
	assigned map[string]int64
}

func (o *pageOwners) reserve(goal string, id int64) {
	pages := ownerPages([]string{goal}, nil)
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, page := range pages {
		key := strings.TrimSuffix(page.URL, "/")
		if o.assigned[key] == 0 {
			o.assigned[key] = id
		}
	}
}

func (o *pageOwners) reuse(rc *researchContext, target string, id int64) bool {
	if o == nil || rc == nil || !slices.ContainsFunc(rc.Pages, func(p report.Page) bool {
		return strings.TrimSuffix(p.URL, "/") == strings.TrimSuffix(target, "/") && len(p.Passages) > 0
	}) {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if owner := o.assigned[strings.TrimSuffix(target, "/")]; owner != 0 {
		return owner != id
	}
	o.assigned[strings.TrimSuffix(target, "/")] = id
	return false
}

// Execute at most one automatic recovery per worker decision loop. Recheck
// authorization before each attempt and never replay a stale element reference.
func (p layerPlanner) browserStep(ctx context.Context, session db.AgentSession, scope *plannerScope, browser **cliSession, action browserCommand) (*browserObservation, error) {
	project := p.claim.Run.ProjectID
	record := func(kind, ref string) error {
		return p.engine.Store.RecordReportProgress(ctx, *p.claim, session, kind, ref)
	}
	if action.Command == "open" && p.engine.BrowserSite == nil && !scope.offeredPage && scope.pages.reuse(scope.Research, action.URL, session.ID) {
		scope.offeredPage = true
		if err := record("browser.reused", action.Command); err != nil {
			return nil, err
		}
		return &browserObservation{Command: "open", URL: action.URL, Notice: "shared_public_page"}, nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !p.engine.browserEnabled(ctx, project, session.Role) {
			return nil, stalled("browser_scope_denied")
		}
		if err := record("browser.started", action.Command); err != nil {
			return nil, err
		}
		start := time.Now()
		obs, err := invokeBound(ctx, session.Role, "playwright_cli", false, func() (*browserObservation, error) {
			if *browser == nil {
				*browser = p.engine.Browser.startCLI(ctx, project, p.engine.BrowserSite)
			}
			return (*browser).act(action)
		})
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		c := *browser
		if c == nil || err != nil && !errors.Is(err, ErrBrowserSnapshot) && !errors.Is(err, resource.ErrBrowserSite) {
			if traceErr := record("browser.failed", browserMetrics{Code: "tool_denied"}.reference(action.Command)); traceErr != nil {
				return nil, traceErr
			}
			return nil, stalled("browser_scope_denied")
		}
		m := c.metrics(start, obs, err)
		status := "browser.completed"
		if err != nil || obs.Failed {
			status = "browser.failed"
			m.Retry = !scope.rebuilt && p.engine.BrowserSite == nil && m.canRetry(action)
		}
		if traceErr := record(status, m.reference(action.Command)); traceErr != nil {
			return nil, traceErr
		}
		if m.Retry {
			scope.rebuilt = true
			_ = c.close(ErrBrowserSnapshot)
			*browser = nil
			action.Command = "open"
			continue
		}
		if errors.Is(err, resource.ErrBrowserSite) {
			return nil, stalled("browser_scope_denied")
		}
		if err != nil {
			return nil, stalled("browser_session_failed")
		}
		if obs.Failed {
			if obs.Notice == "synthetic_dns_blocked" {
				return nil, stalled("browser_dns_blocked")
			}
			c.consecutiveFailures++
			if c.consecutiveFailures >= maxConsecutiveBrowserFailures {
				obs.Notice = "repeated_action_failed"
			}
		} else {
			c.consecutiveFailures = 0
		}
		return obs, nil
	}
}
