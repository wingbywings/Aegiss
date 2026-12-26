package runstore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

type ResearchDiff struct {
	FromVersion   int64               `json:"from_version"`
	ToVersion     int64               `json:"to_version"`
	FromHeadline  string              `json:"from_headline,omitempty"`
	ToHeadline    string              `json:"to_headline,omitempty"`
	FromCollected string              `json:"from_collected_at,omitempty"`
	ToCollected   string              `json:"to_collected_at,omitempty"`
	RecordKey     string              `json:"record_key,omitempty"`
	Summary       ResearchDiffSummary `json:"summary"`
	Items         []ResearchDiffItem  `json:"items"`
	Checks        []ResearchCheck     `json:"checks,omitempty"`
}

type ResearchDiffSummary struct {
	Added     int `json:"added"`
	Removed   int `json:"removed"`
	Changed   int `json:"changed"`
	Unchanged int `json:"unchanged"`
}

type ResearchFieldChange struct {
	Field    string          `json:"field"`
	OldValue json.RawMessage `json:"old_value,omitempty"`
	NewValue json.RawMessage `json:"new_value,omitempty"`
}

type ResearchDiffItem struct {
	Key          string                `json:"key"`
	Title        string                `json:"title,omitempty"`
	Kind         string                `json:"kind"`
	OldRecord    map[string]any        `json:"old_record,omitempty"`
	NewRecord    map[string]any        `json:"new_record,omitempty"`
	FieldChanges []ResearchFieldChange `json:"field_changes,omitempty"`
}

var autoRecordKeyCandidates = []string{"key", "id", "item_key", "pair_key"}

func detectRecordKey(configured string, from, to []map[string]any) string {
	k := strings.TrimSpace(configured)
	if k != "" {
		return k
	}
	if len(from) == 0 && len(to) == 0 {
		return ""
	}
	for _, cand := range autoRecordKeyCandidates {
		ok := true
		hasAny := false
		for _, list := range [][]map[string]any{from, to} {
			for _, rec := range list {
				hasAny = true
				if _, valid := recordScalarKey(rec[cand]); !valid {
					ok = false
					break
				}
			}
			if !ok {
				break
			}
		}
		if hasAny && ok {
			return cand
		}
	}
	return ""
}

func inferRecordTitle(rec map[string]any, fallback string) string {
	for _, f := range []string{"title", "name", "label", "summary", "question"} {
		if s, ok := rec[f].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return fallback
}

func DiffResearch(from, to ResearchSnapshot, fromVersion, toVersion int64, recordKey string) ResearchDiff {
	diff := ResearchDiff{
		FromVersion:   fromVersion,
		ToVersion:     toVersion,
		FromHeadline:  from.Headline,
		ToHeadline:    to.Headline,
		FromCollected: from.CollectedAt,
		ToCollected:   to.CollectedAt,
		Items:         []ResearchDiffItem{},
	}
	keyField := detectRecordKey(recordKey, from.Records, to.Records)
	diff.RecordKey = keyField
	if keyField == "" {
		return diff
	}

	oldIdx := indexRecords(from.Records, keyField)
	newIdx := indexRecords(to.Records, keyField)
	keys := unionKeys(oldIdx, newIdx)
	for _, key := range keys {
		oldRec, oldOK := oldIdx[key]
		newRec, newOK := newIdx[key]
		switch {
		case !oldOK && newOK:
			diff.Summary.Added++
			diff.Items = append(diff.Items, ResearchDiffItem{
				Key:       key,
				Title:     inferRecordTitle(newRec, key),
				Kind:      "added",
				NewRecord: newRec,
			})
		case oldOK && !newOK:
			diff.Summary.Removed++
			diff.Items = append(diff.Items, ResearchDiffItem{
				Key:       key,
				Title:     inferRecordTitle(oldRec, key),
				Kind:      "removed",
				OldRecord: oldRec,
			})
		default:
			changes := compareRecords(oldRec, newRec)
			if len(changes) > 0 {
				diff.Summary.Changed++
				diff.Items = append(diff.Items, ResearchDiffItem{
					Key:          key,
					Title:        inferRecordTitle(newRec, key),
					Kind:         "changed",
					OldRecord:    oldRec,
					NewRecord:    newRec,
					FieldChanges: changes,
				})
			} else {
				diff.Summary.Unchanged++
				diff.Items = append(diff.Items, ResearchDiffItem{
					Key:       key,
					Title:     inferRecordTitle(newRec, key),
					Kind:      "unchanged",
					OldRecord: oldRec,
					NewRecord: newRec,
				})
			}
		}
	}
	priority := func(kind string) int {
		switch kind {
		case "added":
			return 0
		case "changed":
			return 1
		case "removed":
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(diff.Items, func(i, j int) bool {
		pi, pj := priority(diff.Items[i].Kind), priority(diff.Items[j].Kind)
		if pi != pj {
			return pi < pj
		}
		return diff.Items[i].Key < diff.Items[j].Key
	})
	return diff
}

func indexRecords(records []map[string]any, keyField string) map[string]map[string]any {
	out := make(map[string]map[string]any, len(records))
	for _, rec := range records {
		if rec == nil {
			continue
		}
		k, ok := recordScalarKey(rec[keyField])
		if ok {
			out[k] = rec
		}
	}
	return out
}

func compareRecords(oldRec, newRec map[string]any) []ResearchFieldChange {
	seen := make(map[string]bool, len(oldRec)+len(newRec))
	fields := make([]string, 0, len(oldRec)+len(newRec))
	for k := range oldRec {
		if !seen[k] {
			seen[k] = true
			fields = append(fields, k)
		}
	}
	for k := range newRec {
		if !seen[k] {
			seen[k] = true
			fields = append(fields, k)
		}
	}
	sort.Strings(fields)
	var changes []ResearchFieldChange
	for _, f := range fields {
		oldRaw, oldExists := oldRec[f]
		newRaw, newExists := newRec[f]
		oldJSON, _ := canonicalJSON(oldRaw)
		newJSON, _ := canonicalJSON(newRaw)
		if oldExists == newExists && bytes.Equal(oldJSON, newJSON) {
			continue
		}
		var ch ResearchFieldChange
		ch.Field = f
		if oldExists {
			ch.OldValue = json.RawMessage(oldJSON)
		}
		if newExists {
			ch.NewValue = json.RawMessage(newJSON)
		}
		changes = append(changes, ch)
	}
	return changes
}

func unionKeys[T any](a, b map[string]T) []string {
	seen := map[string]bool{}
	for k := range a {
		seen[k] = true
	}
	for k := range b {
		seen[k] = true
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RenderResearchReport preserves the agent's own Markdown report verbatim.
// Only if resolvedReport is empty does it synthesize a minimal fallback summary.
func RenderResearchReport(snap ResearchSnapshot, resolvedReport string) string {
	if strings.TrimSpace(resolvedReport) != "" {
		return resolvedReport
	}
	var b strings.Builder
	if strings.TrimSpace(snap.Headline) != "" {
		fmt.Fprintf(&b, "# %s\n\n", strings.TrimSpace(snap.Headline))
	} else {
		b.WriteString("# 研究报告\n\n")
	}
	if snap.CollectedAt != "" {
		fmt.Fprintf(&b, "- 采集时间：%s\n", snap.CollectedAt)
	}
	if snap.PeriodNo > 0 {
		fmt.Fprintf(&b, "- 期次：第 %d 期\n", snap.PeriodNo)
	}
	if len(snap.Highlights) > 0 {
		b.WriteString("\n## 关键要点\n\n")
		for _, h := range snap.Highlights {
			fmt.Fprintf(&b, "- %s\n", h)
		}
	}
	if len(snap.Records) > 0 {
		fmt.Fprintf(&b, "\n## 结构化结果（%d 条）\n\n", len(snap.Records))
		raw, err := json.MarshalIndent(snap.Records, "", "  ")
		if err == nil {
			fmt.Fprintf(&b, "```json\n%s\n```\n", string(raw))
		}
	}
	if strings.TrimSpace(snap.NextPeriodNotes) != "" {
		fmt.Fprintf(&b, "\n## 下期关注\n\n%s\n", strings.TrimSpace(snap.NextPeriodNotes))
	}
	return b.String()
}
