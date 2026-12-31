package sidequestion

import (
	"fmt"
	"strings"

	"github.com/Autumn-27/norma/llm"
)

// Source identifies a server-validated lookup. Never persist excerpts in
// context_info or replay them as current facts on the next question.
type Source struct {
	Kind   string `json:"kind"`
	ID     int64  `json:"id,omitempty"`
	Before int64  `json:"before,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Query  string `json:"query,omitempty"`
}

// Convert paired tool results to plain evidence for providers that reject
// tool messages without declarations. Never replay arguments or reasoning.
func observationMessages(messages []llm.Message) []llm.Message {
	var out []llm.Message
	for _, m := range llm.MessagesForAPI(messages) {
		var parts []string
		for _, b := range m.Content {
			switch b.Type {
			case llm.BlockText:
				parts = append(parts, b.Text)
			case llm.BlockToolUse:
				parts = append(parts, "[历史调用 "+b.Name+"]")
			case llm.BlockToolResult:
				body := llm.Message{Content: b.Content}
				parts = append(parts, fmt.Sprintf("[历史结果 error=%t] %s", b.IsError, body.Text()))
			}
		}
		if text := strings.Join(parts, "\n"); text != "" {
			out = append(out, llm.Message{Role: m.Role, Content: []llm.ContentBlock{llm.TextBlock(text)}})
		}
	}
	return out
}

// Observation returns an independent, text-only projection, keeping the
// original checkpoint (including provider-specific blocks) unchanged.
func (s Snapshot) Observation(redact func(string) string) Snapshot {
	req := s.Request
	req.Tools = nil
	req.Messages = observationMessages(req.Messages)
	for i, m := range req.Messages {
		req.Messages[i].Content = []llm.ContentBlock{llm.TextBlock(redact(m.Text()))}
	}
	req.System = []string{instruction}
	req.Thinking = "disabled"
	req.DynamicBoundary = 0
	s.Request = req
	return s
}
