package agentrt

import (
	"context"
	"strings"
)

type requestLocaleKey struct{}

// NormalizeLocale normalizes UI locale codes to "zh", "en", or "".
func NormalizeLocale(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case v == "zh" || strings.HasPrefix(v, "zh-") || strings.HasPrefix(v, "zh_"):
		return "zh"
	case v == "en" || strings.HasPrefix(v, "en-") || strings.HasPrefix(v, "en_"):
		return "en"
	default:
		return ""
	}
}

// WithRequestLocale attaches a normalized UI locale to ctx so downstream
// tools (such as @auto's spawn_task) inherit the initiating request's locale.
func WithRequestLocale(ctx context.Context, locale string) context.Context {
	norm := NormalizeLocale(locale)
	if norm == "" {
		return ctx
	}
	return context.WithValue(ctx, requestLocaleKey{}, norm)
}

// RequestLocaleFrom retrieves the UI locale attached by WithRequestLocale.
func RequestLocaleFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(requestLocaleKey{}).(string)
	return NormalizeLocale(v)
}

// OutputLanguageGuidance returns concise English-phrased output-language rules
// tailored to each agent role without constraining internal thinking or tool calls.
func OutputLanguageGuidance(locale, role string) string {
	zh := NormalizeLocale(locale) == "zh"
	const preserve = "Keep code, file paths, commands, identifiers, tool names, fixed enum values (such as observed/inferred/passed/failed/blocked), and verbatim log/error/evidence quotes unchanged."
	if zh {
		switch role {
		case "goals":
			return "Output language: The user's UI language is Simplified Chinese. Internal reasoning and tool calls may use whichever language is most effective, but write all decomposed sub-goal summaries (set_goals) and operational constraint rules (set_constraints) in Simplified Chinese unless the task explicitly requires another language. " + preserve
		case "planner":
			return "Output language: The user's UI language is Simplified Chinese. Internal reasoning and tool calls may use whichever language is most effective, but write all intermediate graph nodes (create_goal, create_intent summary/detail, add_hint), prove_goal summaries, round status updates, and final summaries in Simplified Chinese unless the task explicitly requires another language. " + preserve
		case "worker":
			return "Output language: The user's UI language is Simplified Chinese. Internal reasoning and tool calls may use whichever language is most effective, but write record_fact summary/detail, add_hint, user-facing deliverable prose, and your final outcome summary in Simplified Chinese unless the task explicitly requires another language. " + preserve
		case "mainagent":
			return "Output language: The user's UI language is Simplified Chinese. Internal reasoning and tool calls may use whichever language is most effective, but write task revisions (update_task, create_goal, add_hint, add_constraint, revise_and_restart) and your user-facing final response in Simplified Chinese unless the user explicitly asks for another language. " + preserve
		default:
			return "Output language: The user's UI language is Simplified Chinese. Internal reasoning and tool calls may use whichever language is most effective, but write your user-facing final response in Simplified Chinese unless the user explicitly asks for another language. " + preserve
		}
	}
	switch role {
	case "goals":
		return "Output language: Match the language of the task goal and description for all decomposed sub-goal summaries (set_goals) and operational constraint rules (set_constraints) unless the task explicitly requires another language. Internal reasoning and tool calls may use whichever language is most effective. " + preserve
	case "planner":
		return "Output language: Match the language of the task goal and description for all intermediate graph nodes (create_goal, create_intent summary/detail, add_hint), prove_goal summaries, round status updates, and final summaries unless the task explicitly requires another language. Internal reasoning and tool calls may use whichever language is most effective. " + preserve
	case "worker":
		return "Output language: Match the language of the task and assigned intent for record_fact summary/detail, add_hint, user-facing deliverable prose, and your final outcome summary unless the task explicitly requires another language. Internal reasoning and tool calls may use whichever language is most effective. " + preserve
	case "mainagent":
		return "Output language: Match the language of the user's input for task revisions (update_task, create_goal, add_hint, add_constraint, revise_and_restart) and your user-facing final response unless the user explicitly asks for another language. Internal reasoning and tool calls may use whichever language is most effective. " + preserve
	default:
		return "Output language: Match the language of the user's input for your user-facing final response unless the user explicitly asks for another language. Internal reasoning and tool calls may use whichever language is most effective. " + preserve
	}
}

// AllGoalsVerifiedMessage returns the fallback completion summary in the task locale.
func AllGoalsVerifiedMessage(locale string) string {
	if NormalizeLocale(locale) == "zh" {
		return "所有目标均已验证完成。"
	}
	return "All goals verified."
}
