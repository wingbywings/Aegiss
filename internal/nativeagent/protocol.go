package nativeagent

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// A successful native turn is only a candidate. Never trust the returned
// file paths, receipt IDs or tool summaries. Preserve unknown usage as null.
type event struct {
	Type       string                     `json:"type"`
	Subtype    string                     `json:"subtype"`
	Model      string                     `json:"model"`
	ModelUsage map[string]json.RawMessage `json:"modelUsage"`
	IsError    bool                       `json:"is_error"`
	Stop       string                     `json:"stop_reason"`
	Denied     []json.RawMessage          `json:"permission_denials"`
	Result     string                     `json:"result"`
	Turns      *int64                     `json:"num_turns"`
	Cost       *float64                   `json:"total_cost_usd"`
	Usage      struct {
		Input      *int64 `json:"input_tokens"`
		Output     *int64 `json:"output_tokens"`
		Cached     *int64 `json:"cached_input_tokens"`
		CacheRead  *int64 `json:"cache_read_input_tokens"`
		CacheWrite *int64 `json:"cache_creation_input_tokens"`
	} `json:"usage"`
	Item struct {
		Type   string `json:"type"`
		Text   string `json:"text"`
		Status string `json:"status"`
	} `json:"item"`
}

func (e *event) usage(s *Stats) error {
	u := e.Usage
	for _, p := range []*int64{u.Input, u.Output, u.Cached, u.CacheRead, u.CacheWrite, e.Turns} {
		if p != nil && (*p < 0 || *p > 1<<40) {
			return ErrOutput
		}
	}
	if e.Cost != nil && (*e.Cost < 0 || *e.Cost > 1e6) {
		return ErrOutput
	}
	s.Input, s.Output, s.Cached, s.CacheWrite = u.Input, u.Output, u.CacheRead, u.CacheWrite
	if u.Cached != nil {
		s.Cached = u.Cached
	}
	s.Turns, s.EstimatedUSD = e.Turns, e.Cost
	if len(e.ModelUsage) == 1 {
		for model := range e.ModelUsage {
			if modelName.MatchString(model) {
				s.Model = model
			}
		}
	}
	return nil
}

func parse(id string, raw []byte, stats *Stats) (string, error) {
	if !utf8.Valid(raw) {
		return "", ErrOutput
	}
	var text string
	var completed bool
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e event
		if completed || json.Unmarshal(line, &e) != nil || e.Type == "" {
			return "", ErrOutput
		}
		if modelName.MatchString(e.Model) && e.Model != "unknown" {
			stats.Model = e.Model
		}
		if id == Codex {
			switch e.Type {
			case "error", "turn.failed":
				return "", ErrFailed
			case "item.started", "item.completed":
				if e.Item.Status == "failed" || e.Item.Status == "declined" {
					return "", ErrPermission
				}
				switch e.Item.Type {
				case "command_execution", "mcp_tool_call", "web_search", "collab_tool_call":
					return "", ErrPermission
				case "agent_message":
					if e.Type == "item.completed" {
						text = e.Item.Text
					}
				}
			case "turn.completed":
				if err := e.usage(stats); err != nil {
					return "", err
				}
				turns := int64(1)
				stats.Turns = &turns
				completed = true
			}
			continue
		}
		if e.Type != "result" {
			if id == Grok && e.Type != "" && e.Type != "error" {
				continue
			}
			return "", ErrOutput
		}
		if err := e.usage(stats); err != nil {
			return "", err
		}
		if len(e.Denied) > 0 {
			return "", ErrPermission
		}
		if e.IsError || e.Subtype != "success" || e.Stop != "" && e.Stop != "end_turn" && e.Stop != "stop" {
			return "", ErrFailed
		}
		completed = true
		text = e.Result
	}
	if !completed || strings.TrimSpace(text) == "" {
		return "", ErrOutput
	}
	return text, nil
}
