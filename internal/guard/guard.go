// Package guard enforces Aegiss's PreToolUse governance hook via norma/harness.
package guard

import (
	"context"
	"encoding/json"
	"log"
	"regexp"
	"sync"
	"time"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/wingbywings/Aegiss/internal/intercept"
)

type AuditEntry struct {
	TS      int64  `json:"ts"`
	Tool    string `json:"tool"`
	Action  string `json:"action"` // allow | block
	Reason  string `json:"reason,omitempty"`
	Command string `json:"command,omitempty"`
}

// Hook implements harness.HookRunner cleanly with optional inner hook chaining.
type Hook struct {
	mu          sync.Mutex
	audit       []AuditEntry
	attrib      map[string]int
	coordinator *intercept.Coordinator
	inner       harness.HookRunner
}

func New(coord *intercept.Coordinator, inner harness.HookRunner) *Hook {
	return &Hook{
		attrib:      map[string]int{},
		coordinator: coord,
		inner:       inner,
	}
}

func (g *Hook) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	var replacement []byte
	if g.inner != nil {
		if block, msg, updated := g.inner.PreToolUse(ctx, name, input); block {
			g.record(name, "block", msg, "")
			return true, msg, updated
		} else if len(updated) > 0 {
			input, replacement = updated, updated
		}
	}
	cmd := commandPreview(name, input)
	if g.coordinator == nil {
		g.record(name, "allow", "", cmd)
		return false, "", replacement
	}

	ctx = intercept.WithCall(ctx, name, input)
	ctx, name, input, dec, err := g.coordinator.Assess(ctx, name, input)
	if err != nil {
		g.record(name, "block", err.Error(), "")
		return true, governanceBlockMessage(err.Error()), nil
	}
	cmd = g.coordinator.SafePreview(ctx, commandPreview(name, input))
	if ctx.Err() != nil {
		return true, governanceBlockMessage("execution canceled"), nil
	}
	if !dec.Matched {
		g.record(name, "allow", "", cmd)
		return false, "", replacement
	}

	switch dec.Action {
	case "deny":
		if err := g.coordinator.LogDecision(ctx, dec, name, input); err != nil {
			log.Printf("approval denial persistence failed: %v", err)
		}
		msg := governanceBlockMessage(dec.Reason)
		g.record(name, "block", dec.Reason, cmd)
		return true, msg, nil
	case "ask":
		if ctx.Err() != nil {
			msg := governanceBlockMessage("execution canceled before approval")
			g.record(name, "block", "canceled", cmd)
			return true, msg, nil
		}
		ok, why := g.coordinator.HandleAsk(ctx, dec, name, input)
		if !ok {
			msg := governanceBlockMessage(why)
			g.record(name, "block", why, cmd)
			return true, msg, nil
		}
		g.record(name, "allow", "approved: "+dec.Reason, cmd)
		return false, "", replacement
	case "allow":
		if err := g.coordinator.LogDecision(ctx, dec, name, input); err != nil {
			return true, governanceBlockMessage("approval audit unavailable"), nil
		}
		g.record(name, "allow", dec.Reason, cmd)
		return false, "", replacement
	default:
		return true, governanceBlockMessage("invalid approval decision"), nil
	}
}

var reFailureHint = regexp.MustCompile(`(?i)\b(403|forbidden|blocked|rate.?limit|429|denied)\b`)

func (g *Hook) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
	if g.inner != nil {
		g.inner.PostToolUse(ctx, name, input, result, isErr)
	}
	if name != "Bash" {
		return
	}
	class := "ok"
	switch {
	case reFailureHint.Match(result):
		class = "blocked"
	case isErr:
		class = "error"
	}
	g.mu.Lock()
	g.attrib[class]++
	g.mu.Unlock()
}

func (g *Hook) Stop(ctx context.Context, messages []llm.Message) (bool, []string, string) {
	if g.inner != nil {
		return g.inner.Stop(ctx, messages)
	}
	return false, nil, ""
}

func (g *Hook) Audit() []AuditEntry {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]AuditEntry, len(g.audit))
	copy(out, g.audit)
	return out
}

func (g *Hook) Attributions() map[string]int {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make(map[string]int, len(g.attrib))
	for k, v := range g.attrib {
		out[k] = v
	}
	return out
}

func (g *Hook) record(tool, action, reason, cmd string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.audit = append(g.audit, AuditEntry{TS: time.Now().Unix(), Tool: tool, Action: action, Reason: reason, Command: cmd})
	if len(g.audit) > 2000 {
		g.audit = g.audit[len(g.audit)-2000:]
	}
}

func commandPreview(tool string, input []byte) string {
	switch tool {
	case "Bash", "shell_open":
		var in struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(input, &in) == nil {
			return in.Command
		}
	case "shell_send":
		var in struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(input, &in) == nil {
			return in.Text
		}
	}
	return ""
}

func governanceBlockMessage(reason string) string {
	return "[Aegiss Platform Governance] Tool invocation blocked by operator policy: " + reason + ". Do not retry the identical blocked action."
}
