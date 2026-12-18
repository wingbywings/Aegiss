package agentrt

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/harness"
)

type runTrace struct {
	mu        sync.Mutex
	startedAt time.Time
	id        string
	name      string
	input     string
	at        time.Time
	pending   bool
}

func (tr *runTrace) start(id, name, input string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.id = id
	tr.name = name
	tr.input = input
	tr.at = time.Now()
	tr.pending = true
}

func (tr *runTrace) done(id string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.id == id || id == "" {
		tr.pending = false
	}
}

var reasonHint = map[harness.TerminalReason]string{
	harness.ReasonCompleted:        "completed normally",
	harness.ReasonMaxTurns:         "hit max turns limit",
	harness.ReasonTimeout:          "hit run timeout budget",
	harness.ReasonAbortedTools:     "aborted while executing tools",
	harness.ReasonAbortedStreaming: "aborted while streaming model response",
	harness.ReasonModelError:       "model/provider error",
}

func terminalText(ctx context.Context, term *harness.Terminal, tr *runTrace) (summary, detail string) {
	if term == nil {
		term = &harness.Terminal{}
	}
	reason := term.Reason
	aborted := reason == harness.ReasonAbortedTools || reason == harness.ReasonAbortedStreaming || ctx.Err() != nil

	var sum string
	switch {
	case aborted:
		if _, label, why, ok := AbortReason(ctx); ok {
			sum = fmt.Sprintf("Aborted (%s): %s", label, why)
		} else {
			sum = "Aborted"
		}
	case reason == harness.ReasonMaxTurns:
		sum = "Reached turn limit" + progressSuffix(term, tr)
	case reason == harness.ReasonTimeout:
		sum = "Reached duration limit" + progressSuffix(term, tr)
	case reason == harness.ReasonModelError:
		sum = fmt.Sprintf("Model error: %v", term.Err)
	default:
		sum = string(reason)
	}

	var b strings.Builder
	b.WriteString(sum)
	b.WriteString("\n\n")
	displayReason := string(reason)
	if displayReason == "" {
		displayReason = "context_canceled"
	}
	hint := reasonHint[reason]
	if hint == "" {
		hint = "context canceled without terminal event"
	}
	fmt.Fprintf(&b, "- Terminal reason: `%s` (%s)\n", displayReason, hint)
	if aborted {
		if code, _, why, ok := AbortReason(ctx); ok {
			fmt.Fprintf(&b, "- Abort cause (`%s`): %s\n", code, why)
		}
	}
	if term.Err != nil {
		fmt.Fprintf(&b, "- Error: `%v`\n", term.Err)
	}
	if aborted && strings.TrimSpace(term.Text) != "" {
		b.WriteString("- Partial output before abort:\n\n")
		b.WriteString(term.Text)
		b.WriteString("\n\n")
	}
	if term.Turns > 0 {
		fmt.Fprintf(&b, "- Turns: %d\n", term.Turns)
	}
	if !tr.startedAt.IsZero() {
		fmt.Fprintf(&b, "- Elapsed: %s\n", roundDur(time.Since(tr.startedAt)))
	}
	if u := term.Usage; u.InputTokens+u.OutputTokens+u.CacheReadTokens+u.CacheWriteTokens > 0 {
		fmt.Fprintf(&b, "- Tokens: in=%d out=%d cache_read=%d cache_write=%d\n",
			u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens)
	}
	tr.mu.Lock()
	tname, tpending, tinput, tat := tr.name, tr.pending, tr.input, tr.at
	tr.mu.Unlock()
	if tname != "" {
		if tpending {
			fmt.Fprintf(&b, "- Pending tool `%s` (%s): %s\n", tname, roundDur(time.Since(tat)), firstLine(tinput, 200))
		} else {
			fmt.Fprintf(&b, "- Last completed tool: `%s`\n", tname)
		}
	}
	return sum, b.String()
}

func progressSuffix(term *harness.Terminal, tr *runTrace) string {
	var parts []string
	if term.Turns > 0 {
		parts = append(parts, fmt.Sprintf("%d turns", term.Turns))
	}
	if !tr.startedAt.IsZero() {
		parts = append(parts, roundDur(time.Since(tr.startedAt)))
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func roundDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return d.Round(100 * time.Millisecond).String()
	case d < time.Hour:
		return d.Round(time.Second).String()
	default:
		return d.Round(time.Minute).String()
	}
}
