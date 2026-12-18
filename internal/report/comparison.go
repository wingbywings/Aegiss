package report

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const Output = "comparison.md"
const Validator = "report.sources"

type Brief struct {
	Title     string   `json:"title"`
	Questions []string `json:"questions"`
}
type Finding struct {
	Capability string `json:"capability"`
	Control    string `json:"control"`
	Scenario   string `json:"scenario"`
	Evidence   []int  `json:"evidence"`
}
type Summary struct {
	Conclusion string `json:"conclusion"`
	Tradeoffs  string `json:"tradeoffs"`
	Limits     string `json:"limits"`
}

func clean(s string, min int) bool {
	return utf8.RuneCountInString(strings.TrimSpace(s)) >= min && len(s) <= 1800 && !strings.ContainsAny(s, "<>|\n\r\x00") && !strings.Contains(s, "](") && !strings.Contains(s, "://")
}
func (b Brief) Valid(n int) bool {
	if !clean(b.Title, 4) || len(b.Questions) != n {
		return false
	}
	for _, q := range b.Questions {
		if !clean(q, 5) {
			return false
		}
	}
	return true
}
func (f Finding) Valid(page Page) bool {
	if !clean(f.Capability, 8) || !clean(f.Control, 5) || !clean(f.Scenario, 5) || len(f.Evidence) < 2 || len(f.Evidence) > 5 {
		return false
	}
	seen := map[int]bool{}
	for _, n := range f.Evidence {
		if n < 1 || n > len(page.Passages) || seen[n] {
			return false
		}
		seen[n] = true
	}
	return true
}
func (s Summary) Valid(src []Source) bool {
	if !clean(s.Conclusion, 25) || !clean(s.Tradeoffs, 20) || !clean(s.Limits, 8) {
		return false
	}
	for _, v := range src {
		if !strings.Contains(strings.ToLower(s.Conclusion+" "+s.Tradeoffs), strings.ToLower(v.Label)) {
			return false
		}
	}
	return true
}

type Audit struct {
	Changes string    `json:"changes"`
	Rows    []Finding `json:"rows"`
	Summary Summary   `json:"summary"`
}

// Audit may narrow the citation set, never cite a passage that the reviewer
// did not see. Keep input order so no product inherits another product's proof.
func (a Audit) Valid(pages []Page, notes []Finding) bool {
	if len(a.Rows) != len(pages) || len(notes) != len(pages) || !clean(a.Changes, 4) {
		return false
	}
	labels := make([]Source, len(pages))
	for i, p := range pages {
		labels[i] = p.Source
		if !a.Rows[i].Valid(p) {
			return false
		}
		for _, id := range a.Rows[i].Evidence {
			if !slices.Contains(notes[i].Evidence, id) {
				return false
			}
		}
	}
	if !a.Summary.Valid(labels) {
		return false
	}
	text, _ := json.Marshal([]any{a.Rows, a.Summary})
	for _, claim := range []string{"唯一", "独家", "全球第一", "只有这款", "绝对领先", "一定能", "百分之百", "100%", "；", ";"} {
		if strings.Contains(string(text), claim) {
			return false
		}
	}
	return true
}

func SourceFile(i int) string { return fmt.Sprintf("source-%d.json", i+1) }
func NoteFile(i int) string   { return fmt.Sprintf("notes-%d.json", i+1) }

func Render(pages []Page, audit Audit) string {
	var out strings.Builder
	var names []string
	for _, p := range pages {
		names = append(names, p.Label)
	}
	title := strings.Join(names, "、") + " 对比报告"
	notes, sum := audit.Rows, audit.Summary
	fmt.Fprintf(&out, "# %s\n\n%s\n\n## 能力与使用场景\n\n| 产品 | 核心能力 | 执行权限与限制 | 适用场景 | 依据 |\n|---|---|---|---|---|\n", title, sum.Conclusion)
	for i, f := range notes {
		var ids []string
		for _, id := range f.Evidence {
			ids = append(ids, fmt.Sprint(id))
		}
		fmt.Fprintf(&out, "| %s | %s | %s | %s | [S%d](%s) 第 %s 段 |\n", pages[i].Label, f.Capability, f.Control, f.Scenario, i+1, pages[i].URL, strings.Join(ids, "、"))
	}
	fmt.Fprintf(&out, "\n## 选型建议\n\n%s\n\n## 证据边界\n\n%s\n\n以下为公开资料整理，未进行产品实测。段号对应运行中保存的资料摘录，从 1 起算。\n\n## 资料来源\n\n", sum.Tradeoffs, sum.Limits)
	for i, p := range pages {
		fmt.Fprintf(&out, "- S%d [%s](%s) · %s · `%s`\n", i+1, p.Label, p.URL, p.Retrieved.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02"), SourceFile(i))
	}
	return out.String()
}

// Rebuild the report from the actual verified files. Structural checks do
// not certify the truth of a vendor statement or a model interpretation.
func Check(sources []Source, files map[string][]byte) string {
	var brief Brief
	if len(sources) < 2 || json.Unmarshal(files["brief.json"], &brief) != nil || !brief.Valid(len(sources)) {
		return "report_invalid_brief"
	}
	pages := make([]Page, len(sources))
	notes := make([]Finding, len(sources))
	for i, src := range sources {
		if json.Unmarshal(files[SourceFile(i)], &pages[i]) != nil || pages[i].Source != src || len(pages[i].SHA) != 64 || pages[i].Retrieved.IsZero() {
			return "report_invalid_source"
		}
		if json.Unmarshal(files[NoteFile(i)], &notes[i]) != nil || !notes[i].Valid(pages[i]) {
			return "report_invalid_citation"
		}
	}
	var sum Summary
	if json.Unmarshal(files["summary.json"], &sum) != nil || !sum.Valid(sources) {
		return "report_missing_coverage"
	}
	var audit Audit
	if json.Unmarshal(files["audit.json"], &audit) != nil || !audit.Valid(pages, notes) {
		return "report_invalid_audit"
	}
	if string(files[Output]) != Render(pages, audit) {
		return "report_delivery_mismatch"
	}
	return ""
}
