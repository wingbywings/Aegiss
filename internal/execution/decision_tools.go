package execution

import (
	"encoding/json"
	"strings"

	"github.com/Autumn-27/norma/llm"
	"github.com/wingbywings/Aegiss/internal/capability"
)

// Decision tools only encode a proposal. No provider dispatches operations.
// Both tool and text transports pass through the same ledger and validators.
func decisionTools(worker, canRead bool, uploads ...string) []llm.ToolSchema {
	type schema = map[string]any
	object := func(fields schema, required ...string) schema {
		return schema{"type": "object", "properties": fields, "required": required, "additionalProperties": false}
	}
	text := schema{"type": "string"}
	names := schema{"type": "array", "items": text}
	var ops []string
	for _, item := range capability.Files() {
		ops = append(ops, item.Name)
	}
	step := object(schema{
		"key": text, "operation": schema{"type": "string", "enum": ops}, "inputs": names, "outputs": names, "after": names, "text": text, "column": text,
	}, "key", "operation", "outputs")
	batch := func(field string, item schema, limit int) schema {
		array := schema{"type": "array", "minItems": 1, "items": item}
		if limit > 0 {
			array["maxItems"] = limit
		}
		props := schema{field: array}
		if !worker {
			props["more"] = schema{"type": "boolean"}
		}
		return object(props, field)
	}
	tools := []llm.ToolSchema{
		{Name: "submit_steps", Description: "提交一批文件操作提案，等待系统校验和执行。", InputSchema: batch("steps", step, 32)},
		{Name: "request_input", Description: "仅在无法自行解决的关键阻塞时，写出具体缺口与最少必要问题。不能只写 user 或状态名。", InputSchema: object(schema{"wait": schema{"type": "string", "minLength": 2, "maxLength": 600}}, "wait")},
	}
	if !worker {
		tools = tools[1:]
		inputs := schema{"type": "array", "items": text, "maxItems": len(uploads), "description": "仅限本任务上传附件编号。历史成果和网页已在上下文内，不填文件名、任务或运行编号。"}
		if len(uploads) > 0 {
			inputs["items"] = schema{"type": "string", "enum": uploads}
		}
		w := object(schema{"key": text, "goal": text, "input_versions": inputs, "outputs": names}, "key", "goal", "outputs")
		tools = append(tools, llm.ToolSchema{Name: "add_intent", Description: "每项创建一个只负责单一目标的新 Worker。可一次提交多个独立目标，超出并发数自动排队。每个文件只交给一个 Worker。", InputSchema: batch("workers", w, 0)})
	}
	if canRead {
		tools = append(tools, llm.ToolSchema{Name: "read_files", Description: "一次请求最多八个已授权的文件片段。", InputSchema: object(schema{"read": schema{"type": "array", "items": text, "minItems": 1, "maxItems": 8}}, "read")})
	}
	return tools
}

const rejectedTool = "invalid_decision_tool"

func commandReply(schema llm.ToolSchema, input json.RawMessage) string {
	allowed, _ := schema.InputSchema["properties"].(map[string]any)
	raw := strings.TrimSpace(string(input))
	if schema.Name == "compare_sources" || schema.Name == "extract_source" {
		return raw
	}
	if _, ok := capability.File(schema.Name, nil); ok {
		return singleFileReply(schema.Name, raw, allowed)
	}
	if schema.Name == "review_evidence" {
		if _, ok := decodeVerdict(raw); !ok {
			return rejectedTool
		}
		return raw
	}
	if schema.Name == "prove_goal" {
		if _, ok := decodeProof(raw); !ok {
			return rejectedTool
		}
		return raw
	}
	d, err := decodeDecision(raw)
	if err != nil {
		return rejectedTool
	}
	if d.control() != "" {
		if d.control() != schema.Name {
			return rejectedTool
		}
		return raw
	}
	switch schema.Name {
	case "playwright_cli":
		if d.Browser == nil {
			return rejectedTool
		}
	case "search_project":
		if strings.TrimSpace(d.Search) == "" {
			return rejectedTool
		}
	case "submit_steps":
		if len(d.Steps) == 0 {
			return rejectedTool
		}
		for _, s := range d.Steps {
			if s.Skill != nil || s.Capability != nil {
				return rejectedTool
			}
		}
	case "add_intent":
		if len(d.Workers) == 0 {
			return rejectedTool
		}
		for _, w := range d.Workers {
			if w.Role != "" || len(w.Steps)+len(w.Children) > 0 {
				return rejectedTool
			}
		}
	case "request_input":
		if strings.TrimSpace(d.Wait) == "" {
			return rejectedTool
		}
	case "read_files":
		if len(d.Read) == 0 || len(d.Read) > 8 {
			return rejectedTool
		}
	default:
		return rejectedTool
	}
	return raw
}
