package agentrt

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/intercept"
	"github.com/wingbywings/Aegiss/llmpool"
	"github.com/wingbywings/Aegiss/sidequestion"
)

// Track only the foreground prompt. Goal decomposition has no transcript
// emitter, but shares the planner's exploration activity channel.
func withSessionModel(ctx context.Context) context.Context {
	info := intercept.ContextInfoFrom(ctx)
	if (info.ExplorationID == 0 && info.ConversationID == 0) || info.EmitActivity == nil {
		return ctx
	}
	var mu sync.Mutex
	var last string
	return llmpool.WithModelObserver(ctx, func(model string) {
		mu.Lock()
		defer mu.Unlock()
		if model == "" || model == last {
			return
		}
		last = model
		a := db.Activity{Kind: "model", Worker: info.Worker, Summary: model}
		if info.IntentID > 0 {
			a.NodeID = &info.IntentID
		}
		info.EmitActivity(a)
	})
}

// CaptureRun drives one agent turn over agentcore.Session.Prompt and emits coalesced
// db.Activity records per execution step (thinking, text, tool_use, tool_result, usage, result).
func CaptureRun(ctx context.Context, opts agentcore.Options, input string, emit func(db.Activity)) (string, harness.TerminalReason, error) {
	s := agentcore.NewSession(opts)
	defer s.Close()
	return CaptureRunSession(ctx, s, input, emit)
}

// CaptureRunSession runs Prompt over an existing Session so callers can resume transcripts
// or follow up with settlement prompts on the same conversation.
func CaptureRunSession(ctx context.Context, s *agentcore.Session, input string, emit func(db.Activity)) (string, harness.TerminalReason, error) {
	ctx, trace := intercept.WithTrace(ctx, input, approvalHistory(s.Messages()))
	defer trace.Finish()
	var reason harness.TerminalReason
	rec := func(r db.Activity) {
		if emit != nil {
			emit(r)
		}
	}
	toolNames := map[string]string{}

	var tbuf strings.Builder
	var tkind string
	flush := func() {
		if tbuf.Len() == 0 {
			return
		}
		txt := strings.TrimSpace(tbuf.String())
		k := tkind
		tbuf.Reset()
		tkind = ""
		if txt != "" {
			if k == "text" {
				trace.Append(db.InterceptContextEntry{Kind: k, Text: txt})
			}
			rec(db.Activity{Kind: k, Summary: firstLine(txt, 200), Detail: txt})
		}
	}
	addDelta := func(kind, text string) {
		if text == "" {
			return
		}
		if tkind != "" && tkind != kind {
			flush()
		}
		tkind = kind
		tbuf.WriteString(text)
	}
	lastTool := &runTrace{startedAt: time.Now()}
	var lastUsage *llm.Usage

	var finalText string
	var rerr error
	for ev, err := range s.Prompt(withSessionModel(ctx), input) {
		if err != nil {
			flush()
			if ctx.Err() != nil {
				sum, detail := terminalText(ctx, &harness.Terminal{Reason: reason, Err: ctx.Err()}, lastTool)
				rec(activityWithUsage(db.Activity{Kind: "result", Summary: firstLine(sum, 400), Detail: detail}, lastUsage))
				return finalText, reason, ctx.Err()
			}
			rec(activityWithUsage(db.Activity{Kind: "result", IsError: true, Summary: "Execution error: " + err.Error(), Detail: err.Error()}, lastUsage))
			return finalText, reason, err
		}
		switch ev.Kind {
		case harness.KindToolUse:
			if ev.ToolUse == nil {
				continue
			}
			flush()
			trace.Start(ev.ToolUse.ID, ev.ToolUse.Name, ev.ToolUse.Input)
			toolNames[ev.ToolUse.ID] = ev.ToolUse.Name
			in := string(ev.ToolUse.Input)
			lastTool.start(ev.ToolUse.ID, ev.ToolUse.Name, in)
			rec(db.Activity{
				Kind: "tool_use", Tool: ev.ToolUse.Name, ToolUseID: ev.ToolUse.ID,
				Summary: ev.ToolUse.Name + " " + firstLine(in, 200), Detail: in,
			})
		case harness.KindToolResult:
			if ev.ToolResult == nil {
				continue
			}
			flush()
			out := blocksText(ev.ToolResult.Content)
			trace.Complete(ev.ToolResult.ToolUseID, out, ev.ToolResult.IsError)
			trace.Append(db.InterceptContextEntry{Kind: "tool_result", Tool: toolNames[ev.ToolResult.ToolUseID], ToolUseID: ev.ToolResult.ToolUseID, Text: out, IsError: ev.ToolResult.IsError})
			lastTool.done(ev.ToolResult.ToolUseID)
			rec(db.Activity{
				Kind: "tool_result", Tool: toolNames[ev.ToolResult.ToolUseID], ToolUseID: ev.ToolResult.ToolUseID,
				IsError: ev.ToolResult.IsError, Summary: toolResultSummary(out, ev.ToolResult.IsError), Detail: out,
			})
		case harness.KindText:
			addDelta("text", ev.Text)
		case harness.KindThinking:
			addDelta("thinking", ev.Text)
		case harness.KindUsage:
			if ev.Usage != nil {
				u := *ev.Usage
				lastUsage = &u
				rec(db.Activity{
					Kind: "usage", InputTokens: &u.InputTokens, OutputTokens: &u.OutputTokens,
					CacheReadTokens: &u.CacheReadTokens, CacheWriteTokens: &u.CacheWriteTokens,
				})
			}
		case harness.KindResult:
			if ev.Terminal != nil {
				if ev.Terminal.Reason != harness.ReasonAbortedStreaming {
					sidequestion.Finish(ctx, ev.Terminal.Messages)
				}
				finalText = ev.Terminal.Text
				reason = ev.Terminal.Reason
				if tkind == "text" && strings.TrimSpace(tbuf.String()) == strings.TrimSpace(ev.Terminal.Text) {
					tbuf.Reset()
					tkind = ""
				}
				flush()
				sum, detail := ev.Terminal.Text, ev.Terminal.Text
				if sum == "" || ev.Terminal.Reason == harness.ReasonAbortedTools || ev.Terminal.Reason == harness.ReasonAbortedStreaming {
					sum, detail = terminalText(ctx, ev.Terminal, lastTool)
				}
				u := ev.Terminal.Usage
				rec(db.Activity{
					Kind: "result", IsError: ev.Terminal.Err != nil,
					Summary: firstLine(sum, 400), Detail: detail,
					InputTokens: &u.InputTokens, OutputTokens: &u.OutputTokens,
					CacheReadTokens: &u.CacheReadTokens, CacheWriteTokens: &u.CacheWriteTokens,
				})
				if ev.Terminal.Err != nil {
					rerr = ev.Terminal.Err
				}
			}
		}
	}
	flush()
	return finalText, reason, rerr
}

func activityWithUsage(a db.Activity, usage *llm.Usage) db.Activity {
	if usage == nil {
		return a
	}
	u := *usage
	a.InputTokens = &u.InputTokens
	a.OutputTokens = &u.OutputTokens
	a.CacheReadTokens = &u.CacheReadTokens
	a.CacheWriteTokens = &u.CacheWriteTokens
	return a
}

func blocksText(blocks []llm.ContentBlock) string {
	var b strings.Builder
	for _, bl := range blocks {
		if bl.Type == llm.BlockText && bl.Text != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(bl.Text)
		}
	}
	return b.String()
}

func firstLine(s string, max int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	r := []rune(s)
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

func toolResultSummary(out string, isError bool) string {
	if !isError {
		return firstLine(out, 200)
	}
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lines = append(lines, line)
		if len(lines) == 3 {
			break
		}
	}
	return firstLine(strings.Join(lines, " · "), 240)
}
func approvalHistory(messages []llm.Message) []db.InterceptContextEntry {
	var entries []db.InterceptContextEntry
	for _, message := range messages {
		for _, block := range message.Content {
			entry := db.InterceptContextEntry{Kind: string(message.Role)}
			switch block.Type {
			case llm.BlockText:
				entry.Text = block.Text
			case llm.BlockToolUse:
				entry.Kind, entry.Tool, entry.ToolUseID, entry.Text = "tool_use", block.Name, block.ID, string(block.Input)
			case llm.BlockToolResult:
				entry.Kind, entry.ToolUseID, entry.Text, entry.IsError = "tool_result", block.ToolUseID, blocksText(block.Content), block.IsError
			default:
				continue
			}
			entries = append(entries, entry)
		}
	}
	return entries
}
