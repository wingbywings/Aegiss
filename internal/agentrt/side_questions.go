package agentrt

import (
	"context"
	"fmt"
	"strings"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/sidequestion"
)

// SideParentKey locates a side-question stream across conversations, main agents, or workers.
type SideParentKey struct {
	ConversationID int64
	ExplorationID  int64
	IntentID       int64
}

type sideParentKeyCtx struct{}

func WithSideParent(ctx context.Context, p sidequestion.Parent) context.Context {
	return context.WithValue(ctx, sideParentKeyCtx{}, p)
}

func attachSideCapture(ctx context.Context, opts *agentcore.Options, p sidequestion.Parent, model string, windowTokens int) context.Context {
	if p.ConversationID == 0 && p.ExplorationID == 0 {
		return ctx
	}
	if opts.Provider != nil {
		if windowTokens <= 0 {
			windowTokens = 128000
		}
		opts.Provider = sidequestion.Bind(opts.Provider, sidequestion.Model{
			Name:         model,
			Model:        model,
			Streaming:    !opts.NonStreaming,
			WindowTokens: windowTokens,
		})
	}
	ctx, opts.Deps = sidequestion.Attach(ctx, p, opts.Deps, opts.Provider)
	return ctx
}

// SideQuestionRunner executes /btw side questions against persisted checkpoints without modifying main execution.
type SideQuestionRunner struct {
	store *db.AegissStore
	prov  llm.Provider
	model sidequestion.Model
}

func NewSideQuestionRunner(store *db.AegissStore, prov llm.Provider, model sidequestion.Model) *SideQuestionRunner {
	return &SideQuestionRunner{store: store, prov: prov, model: model}
}

func (r *SideQuestionRunner) Ask(ctx context.Context, parent sidequestion.Parent, clientID, question string, publish func(sidequestion.Exchange)) (*sidequestion.Exchange, error) {
	return r.AskWithLocale(ctx, parent, clientID, question, "", publish)
}

func (r *SideQuestionRunner) AskWithLocale(ctx context.Context, parent sidequestion.Parent, clientID, question, locale string, publish func(sidequestion.Exchange)) (*sidequestion.Exchange, error) {
	if r == nil || r.store == nil {
		return nil, fmt.Errorf("side-question store not initialized")
	}
	snap, err := r.store.SideSnapshot(ctx, parent.Key())
	if err != nil {
		return nil, err
	}
	if snap == nil {
		snap = &sidequestion.Snapshot{
			Parent: parent,
			Model:  r.model,
			Request: llm.CompletionRequest{
				Messages: []llm.Message{llm.UserText("(session context not captured yet)")},
			},
		}
	}
	ex, existing, err := r.store.StartSideRequest(ctx, parent, *snap, clientID, question)
	if err != nil {
		return nil, err
	}
	if existing {
		return ex, nil
	}

	mem, _ := r.store.SideMemory(ctx, parent.Key())
	svc := sidequestion.SideQuestionService{Provider: r.prov}
	var seq int64
	replay := sidequestion.Replay{
		Memory: mem,
		Load: func(ctx context.Context, afterOrdinal int64) ([]sidequestion.Exchange, error) {
			all, err := r.store.ListSideRequests(ctx, parent.Key(), 100)
			if err != nil {
				return nil, err
			}
			var out []sidequestion.Exchange
			for _, item := range all {
				if item.Ordinal > afterOrdinal && item.Ordinal < ex.Ordinal && item.Status == "completed" {
					out = append(out, item)
				}
			}
			return out, nil
		},
		Save: func(ctx context.Context, m sidequestion.Memory) error {
			return r.store.SaveSideMemory(ctx, parent.Key(), m)
		},
	}
	opts := sidequestion.ContextOptions{OutputTokens: sidequestion.DefaultOutputTokens, Locale: NormalizeLocale(locale)}
	ans, ctxInfo, askErr := svc.Respond(ctx, *snap, question, replay, opts, func(partial sidequestion.Answer, ci sidequestion.ContextInfo) {
		seq++
		_ = r.store.UpdateSideRequest(ctx, ex.ID, "running", partial.Text, "", seq, partial.Usage, ci)
		if publish != nil {
			cp := *ex
			cp.Answer = partial.Text
			cp.Sequence = seq
			cp.Usage = partial.Usage
			cp.Context = ci
			publish(cp)
		}
	})
	status := "completed"
	errText := ""
	if askErr != nil {
		if ctx.Err() != nil {
			status = "cancelled"
		} else {
			status = "failed"
		}
		errText = askErr.Error()
	}
	seq++
	_ = r.store.UpdateSideRequest(ctx, ex.ID, status, ans.Text, errText, seq, ans.Usage, ctxInfo)
	ex.Status = status
	ex.Answer = ans.Text
	ex.Error = errText
	ex.Sequence = seq
	ex.Usage = ans.Usage
	ex.Context = ctxInfo
	if publish != nil {
		publish(*ex)
	}
	return ex, askErr
}

func GenerateAutoTitle(ctx context.Context, prov llm.Provider, model, firstMessage string) string {
	return GenerateAutoTitleForLocale(ctx, prov, model, firstMessage, "")
}

func GenerateAutoTitleForLocale(ctx context.Context, prov llm.Provider, model, firstMessage, locale string) string {
	firstMessage = strings.TrimSpace(firstMessage)
	if prov == nil || firstMessage == "" {
		return firstLine(firstMessage, 48)
	}
	prompt := fmt.Sprintf("Summarize the user request into a concise conversation title in the same language as the user request (3-6 words, plain text, no quotes):\n\n%s", firstLine(firstMessage, 300))
	if NormalizeLocale(locale) == "zh" {
		prompt = fmt.Sprintf("Summarize the user request into a concise conversation title in Simplified Chinese (3-12 Chinese characters, plain text, no quotes):\n\n%s", firstLine(firstMessage, 300))
	}
	msg, _, _, err := prov.Complete(ctx, llm.CompletionRequest{
		Messages: []llm.Message{llm.UserText(prompt)},
	})
	if err != nil {
		return firstLine(firstMessage, 48)
	}
	title := strings.Trim(strings.TrimSpace(msg.Text()), "\"'`")
	if title == "" {
		return firstLine(firstMessage, 48)
	}
	return firstLine(title, 64)
}
