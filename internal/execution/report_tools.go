package execution

import (
	"maps"
	"slices"

	"github.com/Autumn-27/norma/llm"
)

// The comparison workflow binds a single schema per stage. No source or
// destination can be selected by the returned tool arguments.
func reportTool(stage string) llm.ToolSchema {
	type schema = map[string]any
	object := func(fields schema) schema {
		return schema{"type": "object", "properties": fields, "required": slices.Sorted(maps.Keys(fields)), "additionalProperties": false}
	}
	array := func(items schema) schema { return schema{"type": "array", "items": items} }
	text := schema{"type": "string"}
	finding := object(schema{"capability": text, "control": text, "scenario": text, "evidence": array(schema{"type": "integer"})})
	summary := object(schema{"conclusion": text, "tradeoffs": text, "limits": text})
	tool := llm.ToolSchema{Name: "compare_sources", Description: "根据指定来源完成当前对比阶段。"}
	switch stage {
	case "plan":
		tool.InputSchema = object(schema{"title": text, "questions": array(text)})
	case "extract":
		tool.Name = "extract_source"
		tool.Description = "提取本次指定来源的要点与原文依据。"
		tool.InputSchema = finding
	case "synthesize":
		tool.InputSchema = summary
	case "audit":
		tool.InputSchema = object(schema{"changes": text, "summary": summary, "rows": array(finding)})
	}
	return tool
}
