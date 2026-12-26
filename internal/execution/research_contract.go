package execution

import (
	"encoding/json"
	"errors"

	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

const researchInstructions = "The planner submits after workers finish. Only tool calls inside completed worker attempts populate current_receipts; planner Bash/WebFetch calls do not create submittable receipts. Read frozen_input.scope (objective, deliverable_spec, methodology, record_key, continuity_mode, advancement_mode, sources) and frozen_input.previous (when continuity_mode is carryover). Submit a general_v1 object containing: headline (concise one-sentence takeaway), report_file (relative workspace Markdown path written by a worker, preferred) or report_markdown (inline Markdown report directly answering objective and deliverable_spec), optional highlights (key takeaways), optional records (JSON array of structured items matching your task, e.g. arbitrage market pairs with descriptions/links/prices/profits) or records_file (relative workspace JSON array path), optional next_period_notes (observations/verified endpoints for the next period), checks (for required non-waived sources), and evidence (receipt_ids and fact_ids from completed current-revision workers). The main summary report (report_file/report_markdown), headline, and highlights are for human readers: omit all process and intermediate data (collection steps, API/tool call traces, scan/pagination/filter counts, rejected candidates, retry/error logs, internal IDs/receipts, raw field names), retain only final decision-useful data and conclusions, and write in plain, human-friendly language (avoiding unnecessary technical jargon). Save process data or technical diagnostics in a separate workspace file (e.g., process_report.md) if needed, and keep technical carryover (verified endpoints, filters, script paths) in next_period_notes. If scope.record_key is set, every record must contain a unique non-empty scalar value for that key field. Each required non-waived source needs a matching successful receipt: webpage sources accept a matching WebFetch 2xx receipt or a trusted same-site native API tool 2xx receipt (e.g. kalshi_market/polymarket_market); tool sources accept a successful receipt from that declared tool; waived, reference, and optional (required=false) sources do not block submission. Never invent data or reuse earlier receipts. A draft is not success: fix errors and call research_submit again (use repair_version_id to merge fixes onto the latest draft)."

func researchSubmitSchema() map[string]any {
	type schema = map[string]any
	object := func(fields schema, required ...string) schema {
		o := schema{"type": "object", "properties": fields, "additionalProperties": false}
		if len(required) > 0 {
			o["required"] = required
		}
		return o
	}
	array := func(item schema, max int) schema { return schema{"type": "array", "items": item, "maxItems": max} }
	enum := func(values ...string) schema { return schema{"type": "string", "enum": values} }
	text, integer := schema{"type": "string"}, schema{"type": "integer"}
	instant := schema{"type": "string", "description": "Actual RFC3339 timestamp with timezone"}
	evidence := object(schema{
		"receipt_ids":    array(integer, 64),
		"fact_ids":       array(integer, 64),
		"exploration_id": integer,
		"revision":       integer,
		"attempt_id":     integer,
		"artifact_id":    integer,
	})
	check := object(schema{
		"source_id":  text,
		"checked_at": instant,
		"status":     enum("ok", "failed", "skipped"),
		"receipt_id": integer,
		"reason":     text,
	}, "source_id", "checked_at", "status")
	data := object(schema{
		"schema_version":    schema{"type": "integer", "enum": []int{1}},
		"template":          enum(db.ResearchTemplateGeneral),
		"series_id":         integer,
		"period_no":         integer,
		"collected_at":      instant,
		"headline":          schema{"type": "string", "description": "Concise, plain-language one-sentence summary of this period's final decision-useful findings (no process data or technical jargon)"},
		"highlights":        schema{"type": "array", "items": text, "maxItems": db.MaxResearchHighlights, "description": "Concise, plain-language bullet points of final decision-useful findings only (omit process counts and technical jargon)"},
		"report_markdown":   schema{"type": "string", "description": "User-facing Markdown summary report in plain, human-friendly language answering objective and deliverable_spec; omit all process/intermediate data (save process details in a separate workspace file if needed) and keep only final decision-useful data (use report_file instead for worker-written reports)"},
		"report_file":       schema{"type": "string", "description": "Relative path to a worker-written user-facing Markdown summary report inside the task workspace (preferred; plain human-friendly language, final decision-useful data only, no process data)"},
		"records":           array(schema{"type": "object"}, db.MaxResearchRecords),
		"records_file":      schema{"type": "string", "description": "Relative path to a worker-written JSON array file inside the task workspace"},
		"checks":            array(check, 256),
		"evidence":          evidence,
		"next_period_notes": schema{"type": "string", "description": "Technical/process carryover for the next period (verified endpoints, filters, script paths, anomalies, follow-ups) — keep these out of the user-facing main report"},
	}, "headline")
	return object(schema{
		"data":              data,
		"repair_version_id": schema{"type": "integer", "description": "Latest draft ID of this task and revision. Non-empty fields replace previous draft values."},
	}, "data")
}

func researchSubmitInputError(err error) string {
	msg := "research_submit input invalid"
	if err != nil {
		msg = toolError(msg, err)
	}
	return clipToolError(msg+". Provide {data:{headline:..., report_file|report_markdown:..., evidence:{receipt_ids:[...]}}} and optional repair_version_id.", 260)
}

func researchDecodeError(val db.ResearchValidation) string {
	msg := "research_submit rejected"
	if len(val.Issues) > 0 {
		msg = toolError(msg, errors.New(val.Issues[0].Message))
	}
	return clipToolError(msg+". Use integer receipt_ids and valid general_v1 fields.", 240)
}

// Keep actionable errors ahead of any large snapshot or report in the context.
func researchFeedback(v *db.ResearchVersion, val db.ResearchValidation, err error) actool.Result {
	if v == nil && len(val.Issues) == 1 && val.Issues[0].Code == "invalid_json" {
		return actool.Errorf(researchDecodeError(val))
	}
	if err != nil && len(val.Issues) == 0 {
		if errors.Is(err, db.ErrResearchConflict) {
			return actool.Errorf("Research was not saved: draft or task revision changed. Read research_status and research_context before resubmitting.")
		}
		return actool.Errorf(clipToolError(toolError("Research was not saved", err)+". Check task state and current revision with research_status.", 240))
	}
	out := map[string]any{"ok": val.OK, "validation": val}
	if v != nil {
		out["version_id"] = v.ID
		out["status"] = v.Status
	}
	if !val.OK {
		if v != nil {
			out["repair_version_id"] = v.ID
		}
		out["action"] = "Correct each issue path, then resubmit via research_submit (pass repair_version_id to merge onto the latest draft). Read research_context for scope and current_receipts. Do not close this task yet."
		problems := append(append([]db.ResearchIssue{}, val.Issues...), val.Gaps...)
		out["issue_count"] = len(problems)
		out["validation"] = db.ResearchValidation{Issues: problems[:min(8, len(problems))]}
	}
	raw, _ := json.Marshal(out)
	if !val.OK {
		return actool.Errorf(string(raw))
	}
	return actool.Text(string(raw))
}
