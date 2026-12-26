package agentrt

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

const (
	taskSummaryTimeout      = 20 * time.Second
	taskSummaryMaxInput     = 6000
	taskSummaryMaxFieldLen  = 600
	taskSummaryMaxOutputLen = 4000
)

func (p *Planner) synthesizeTaskSummary(ctx context.Context, exp *db.Exploration, ts graphStore, fallback string) string {
	if p == nil || p.cfg.Provider == nil || exp == nil || ts == nil {
		return fallback
	}
	if ctx.Err() != nil {
		return fallback
	}
	prompt := buildTaskSummaryPrompt(ctx, exp, ts)
	if prompt == "" {
		return fallback
	}
	summaryCtx, cancel := context.WithTimeout(ctx, taskSummaryTimeout)
	defer cancel()
	msg, _, _, err := p.cfg.Provider.Complete(summaryCtx, llm.CompletionRequest{
		Messages: []llm.Message{llm.UserText(prompt)},
	})
	if err != nil {
		return fallback
	}
	out := strings.TrimSpace(msg.Text())
	if out == "" {
		return fallback
	}
	return truncateRunes(out, taskSummaryMaxOutputLen)
}

func buildTaskSummaryPrompt(ctx context.Context, exp *db.Exploration, ts graphStore) string {
	nodes, err := ts.ListNodes(ctx)
	if err != nil {
		return ""
	}
	edges, err := ts.ListEdges(ctx)
	if err != nil {
		return ""
	}

	byID := make(map[int64]*db.ExplorationNode, len(nodes))
	goals := make([]*db.ExplorationNode, 0)
	for _, n := range nodes {
		if n == nil {
			continue
		}
		if exp.Revision > 0 && n.Revision != 0 && n.Revision != exp.Revision {
			continue
		}
		byID[n.ID] = n
		if n.Kind == db.NodeKindGoal {
			goals = append(goals, n)
		}
	}
	if len(goals) == 0 {
		return ""
	}

	proofsByGoal := make(map[int64][]*db.ExplorationNode, len(goals))
	for _, e := range edges {
		if e.Rel != "proves" {
			continue
		}
		f := byID[e.SrcID]
		if f == nil || f.Kind != db.NodeKindFact || f.State != db.StateFactConfirmed {
			continue
		}
		proofsByGoal[e.DstID] = append(proofsByGoal[e.DstID], f)
	}

	var b strings.Builder
	b.WriteString("You are writing the final user-facing task summary after all task goals were completed.\n")
	if NormalizeLocale(exp.OutputLocale) == "zh" {
		b.WriteString("Language: Write in Simplified Chinese unless the task explicitly requires another language.\n")
	} else {
		b.WriteString("Language: Match the language of the task goal and description unless the task explicitly requires another language.\n")
	}
	b.WriteString(`Rules:
- Focus on the real purpose of the user's task: present only core conclusions, final decision-useful data/findings, and actionable recommendations if relevant.
- Omit all process and intermediate data (e.g., collection or crawling steps, pagination/scan/filter counts, API or tool calls, filtering funnels, rejected candidates, retries/errors, intermediate calculations, scripts, or verification/acceptance steps). If process or technical details are needed, they belong in a separate companion report, never in this summary.
- Retain only final data that directly supports judgment or decision-making, and express it in plain, natural, human-friendly language that a non-technical reader can immediately understand (avoid engineering jargon, raw API/JSON field names, parameter syntax, code snippets, or unexplained technical acronyms; translate necessary concepts into everyday wording).
- Structure it cleanly for quick reading: one concise overview paragraph, optionally followed by 2-5 bullet points.
- Strictly avoid internal IDs (e.g., goal #, fact #, intent #, receipt #, attempt #).
- Do NOT list evidence filenames, file paths, SHA-256 hashes, command exit codes, or verification/acceptance steps.
- Only state conclusions supported by the verified goals and findings below. Do not invent new facts.

`)

	fmt.Fprintf(&b, "Task Goal: %s\n", truncateRunes(strings.TrimSpace(exp.Goal), 1000))
	if desc := strings.TrimSpace(exp.Description); desc != "" {
		fmt.Fprintf(&b, "Task Description: %s\n", truncateRunes(desc, 1000))
	}
	b.WriteString("\nVerified Goals & Findings:\n")

	for i, g := range goals {
		if b.Len() >= taskSummaryMaxInput {
			break
		}
		gp := decodeNodePayload(g.Payload)
		gSummary := truncateRunes(payloadString(gp, "summary"), taskSummaryMaxFieldLen)
		gRes := truncateRunes(payloadString(gp, "resolution"), taskSummaryMaxFieldLen)
		fmt.Fprintf(&b, "\n%d. %s\n", i+1, gSummary)
		if gRes != "" {
			fmt.Fprintf(&b, "   Resolution: %s\n", gRes)
		}
		for _, f := range proofsByGoal[g.ID] {
			if b.Len() >= taskSummaryMaxInput {
				break
			}
			fp := decodeNodePayload(f.Payload)
			fSummary := truncateRunes(payloadString(fp, "summary"), taskSummaryMaxFieldLen)
			fBody := payloadString(fp, "detail")
			if fBody == "" {
				fBody = payloadString(fp, "evidence")
			}
			fBody = truncateRunes(fBody, taskSummaryMaxFieldLen)
			if fSummary != "" {
				fmt.Fprintf(&b, "   - Finding: %s\n", fSummary)
			}
			if fBody != "" && fBody != fSummary {
				fmt.Fprintf(&b, "     Details: %s\n", fBody)
			}
		}
	}
	return b.String()
}

func decodeNodePayload(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var p map[string]any
	_ = json.Unmarshal(raw, &p)
	return p
}

func payloadString(p map[string]any, key string) string {
	if p == nil {
		return ""
	}
	s, _ := p[key].(string)
	return strings.TrimSpace(s)
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 || utf8.RuneCountInString(s) <= maxLen {
		return s
	}
	r := []rune(s)
	return string(r[:maxLen]) + "..."
}
