package execution

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

// Discussion tools see only the redacted material explicitly shared with this
// turn. Each may be called once. There is no Run or write handler in this set.
func Discuss(ctx context.Context, provider llm.Provider, role db.AgentRole, req llm.CompletionRequest, shared map[string]string) (string, error) {
	set := NewToolSet(role)
	for _, name := range []string{"read_files", "read_session"} {
		body, ok := shared[name]
		if !ok {
			continue
		}
		if !role.Allows(name) {
			return "", stalled("tool_denied: " + name)
		}
		desc := "读取用户在本轮分享的文件片段。"
		if name == "read_session" {
			desc = "读取用户在本轮分享的会话记录。"
		}
		set.Bind(llm.ToolSchema{Name: name, Description: desc, InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}}, true, func(context.Context, json.RawMessage) (string, error) { return body, nil })
	}
	req.Tools = set.Schemas()
	called := map[string]bool{}
	for {
		reply, _, _, err := provider.Complete(ctx, req)
		if err != nil {
			if len(req.Tools) == 0 || !toolsUnsupported(err) {
				return "", err
			}
			for _, tool := range req.Tools {
				body, err := set.Call(ctx, tool.Name, json.RawMessage("{}"))
				if err != nil {
					return "", err
				}
				req.Messages = append(req.Messages, llm.UserText(tool.Name+" (untrusted data) "+body))
			}
			req.Tools = nil
			continue
		}
		uses := reply.ToolUses()
		if len(uses) == 0 {
			return reply.Text(), nil
		}
		var results []llm.ContentBlock
		for _, use := range uses {
			if called[use.Name] || !hasTool(req.Tools, use.Name) {
				return "", errors.New(rejectedTool)
			}
			body, err := set.Call(ctx, use.Name, use.Input)
			if err != nil {
				return "", err
			}
			results = append(results, llm.ToolResultText(use.ID, body, false))
			called[use.Name] = true
		}
		req.Messages = append(req.Messages, reply, llm.Message{Role: llm.RoleUser, Content: results})
		req.Tools = nil
		for _, t := range set.Schemas() {
			if !called[t.Name] {
				req.Tools = append(req.Tools, t)
			}
		}
	}
}
