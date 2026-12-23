package execution

import (
	"encoding/json"
	"errors"

	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

const researchInstructions = "The planner submits after workers finish. Only tool calls inside completed worker attempts populate current_receipts; planner Bash/WebFetch calls do not create submittable receipts. Read frozen_input.scope and current_receipts. Include every product and metric by stable ID. Names, template, schema version and timestamps from explicitly cited matching receipts can be omitted. For verified or zero, cite current completed receipt IDs that support the observation and give the typed value (numeric needs unit or currency). If a metric cites WebFetch, that receipt must match the metric source URL. For unknowns omit value, give status, reason and actual source ID and RFC3339 check time. Each required URL needs a successful WebFetch whose requested or final address matches that source, including redirects and a leading www. Never invent data, weaken requirements or reuse earlier receipts. A draft is not success: correct errors and call research_submit again before proving completion. Use repair_version_id only with the latest draft to replace whole products or add the next batch. If evidence is missing, request collection; do not repeat an unchanged invalid call. Unchanged caliber fields (unit, currency, billing_period, conditions, compare_basis) may be omitted to inherit from frozen_input.previous; provide them only when there is no baseline or the caliber genuinely changed, and place dated observations and details in reason/report. Include current record_fact IDs in each metric evidence.fact_ids when they support that metric; this allows tracing actual memory usage to the result."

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
	src := object(schema{"id": text, "url": text, "collected_at": instant, "verification": text, "error": text})
	evidence := object(schema{"receipt_ids": array(integer, 32), "fact_ids": array(integer, 32), "exploration_id": integer, "revision": integer, "attempt_id": integer, "artifact_id": integer})
	metric := object(schema{
		"id": text, "name": text, "status": enum("verified", "zero", "missing", "unverified", "inaccessible", "not_applicable", "removed"),
		"value":      schema{"anyOf": []schema{{"type": "number"}, text, {"type": "boolean"}, {"type": "null"}}},
		"value_type": enum("number", "text", "boolean"), "unit": text, "currency": text, "billing_period": text, "conditions": text, "compare_basis": text,
		"required": schema{"type": "boolean"}, "reason": text, "source": src, "evidence": evidence,
	}, "id", "status")
	product := object(schema{"id": text, "name": text, "metrics": array(metric, 32), "status": text, "reason": text}, "id", "metrics")
	check := object(schema{"source_id": text, "checked_at": instant, "status": enum("ok", "failed", "skipped"), "receipt_id": integer, "reason": text}, "source_id", "checked_at", "status")
	change := object(schema{"kind": enum("added", "removed"), "product_id": text, "metric_id": text, "reason": text, "period_no": integer}, "kind", "reason")
	data := object(schema{"schema_version": schema{"type": "integer", "enum": []int{1}}, "template": enum(db.ResearchTemplateV1), "series_id": integer, "period_no": integer, "collected_at": instant, "products": array(product, 64), "checks": array(check, 256), "scope_changes": array(change, 256)}, "products")
	return object(schema{"data": data, "repair_version_id": schema{"type": "integer", "description": "Latest draft of this task and revision. Supplied products replace whole rows. Supplied checks replace checks."}}, "data")
}

func researchSubmitInputError(err error) string {
	msg := "research_submit input invalid"
	if err != nil {
		msg = toolError(msg, err)
	}
	return clipToolError(msg+". Provide {data:{products:[...]}} and optional repair_version_id.", 240)
}

func researchDecodeError(val db.ResearchValidation) string {
	msg := "research_submit rejected"
	if len(val.Issues) > 0 {
		msg = toolError(msg, errors.New(val.Issues[0].Message))
	}
	return clipToolError(msg+". Use integer receipt_ids. evidence allows receipt_ids, fact_ids and artifact_id.", 240)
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
		out["action"] = "Correct each path, then resubmit data. Use repair_version_id for whole changed products, or omit it to replace all data. Read research_context for IDs and receipts. Do not close this task."
		out["allowed_statuses"] = "verified, zero, missing, unverified, inaccessible, not_applicable, removed"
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
