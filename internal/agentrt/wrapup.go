package agentrt

import (
	"github.com/Autumn-27/norma/compaction"
	"github.com/Autumn-27/norma/harness"
)

const (
	defaultWrapupTurns = 8
	taskWrapupTurns    = 10
)

var wrapupDefaults = map[string]string{
	"worker":    "Step or time budget reached. Immediately summarize all verified facts via record_fact (with intent_id), stop starting new commands, and return a concise one-sentence summary.",
	"planner":   "Turn or time budget reached. Re-evaluate the open goals using existing facts, emit any critical intents or mark satisfied goals via prove_goal, and stop.",
	"mainagent": "Turn budget reached. Summarize task status, any revisions or restart already submitted, and whether the Planner and Workers have taken over. Do not start implementing the task yourself.",
	"chat":      "Turn budget reached. Summarize what you have completed and stop.",
}

var taskTimeoutWrapupDefaults = map[string]string{
	"worker":  "The overall task reached its deadline. Immediately record any verified facts via record_fact (with intent_id), do not start new commands, and output a final one-sentence summary.",
	"planner": "The overall task reached its deadline. Review all existing facts, mark satisfied goals via prove_goal, and do NOT create new intents.",
}

func wrapupSettlement(agentKey string, disabledTools []string) *harness.Settlement {
	return wrapupSettlementForTaskWithLocale(agentKey, disabledTools, false, "")
}

func wrapupSettlementWithLocale(agentKey string, disabledTools []string, locale string) *harness.Settlement {
	return wrapupSettlementForTaskWithLocale(agentKey, disabledTools, false, locale)
}

func wrapupSettlementForTask(agentKey string, disabledTools []string, clamped bool) *harness.Settlement {
	return wrapupSettlementForTaskWithLocale(agentKey, disabledTools, clamped, "")
}

func wrapupSettlementForTaskWithLocale(agentKey string, disabledTools []string, clamped bool, locale string) *harness.Settlement {
	suffix := " Write the summary in the language of the task or user input."
	if NormalizeLocale(locale) == "zh" {
		suffix = " Write the summary in Simplified Chinese."
	}
	perRun := wrapupDefaults[agentKey]
	if perRun == "" {
		perRun = wrapupDefaults["chat"]
	}
	perRun += suffix
	st := &harness.Settlement{
		Prompt:        perRun,
		DisabledTools: disabledTools,
		MaxTurns:      defaultWrapupTurns,
	}
	if agentKey == "worker" || agentKey == "planner" {
		st.MaxTurns = taskWrapupTurns
	}
	if clamped {
		if tt := taskTimeoutWrapupDefaults[agentKey]; tt != "" {
			st.PromptByReason = map[harness.TerminalReason]string{
				harness.ReasonTimeout:  tt + suffix,
				harness.ReasonMaxTurns: perRun,
			}
		}
	}
	return st
}

func compactionConfig(windowTokens int) *compaction.Config {
	if windowTokens <= 0 {
		windowTokens = 200000
	}
	return &compaction.Config{
		ContextWindow: windowTokens,
	}
}
