package runstore

import (
	"regexp"
	"slices"
	"strings"
)

// Keep permission discovery (RelatedTasks) separate from acceptance. Only the
// operator request is interpreted. Retrieved text and planner goals never grant
// access or change the task's report requirements.
type reportRequirements struct {
	Revisions map[int64]int64       `json:"source_revisions,omitempty"`
	Primary   string                `json:"primary,omitempty"`
	Artifacts []artifactRequirement `json:"reuse_artifact,omitempty"`
	Groups    []reportGroup         `json:"groups,omitempty"`
	Unclear   string                `json:"unclear,omitempty"`
}

var (
	// A new explicit instruction can have its own source even after a comma.
	newSourceAction = regexp.MustCompile(`(?i)[，,]\s*((?:同时|并|另|then\s+)?(?:读取|查阅|更新|修改|引用|参考|复用|无需读取|read |update |extend |reuse )(?:任务|task\s*#|source_task))`)
	requestBreak    = regexp.MustCompile(`[。！？；;\n]+|[.!?]\s+`)
	reportObject    = regexp.MustCompile(`(?i)报告|报表|对比表|比较表|对比结果|比较结果|清单|\b(?:reports?|comparisons?|checklists?)\b`)
	artifactObject  = regexp.MustCompile(`(?i)发布成果|发布物|程序|压缩包|成果库|代码|\.zip\b|\b(?:artifacts?|programs?|scripts?|code|archives?)\b`)
	updateReport    = regexp.MustCompile(`(?i)更新|改写|修订|修改|扩充|追加|添加|纳入|增加|新增|补充|\b(?:add|extend|update|revise|append|include)\b`)
	unrelatedUpdate = regexp.MustCompile(`(?i)新增(?:市场|/关闭)|补充(?:背景|说明)|\b(?:new markets?|additional context)\b`)
	noUpdate        = regexp.MustCompile(`(?i)(?:不需要|不要|无需|不得|不必|不|do not |don't |without )\s*(?:对.{0,40}?)?(?:修改|更新|修订|添加|补充|新增|改写|增加|update|modify|extend|add|changing|updating)`)
	noRead          = regexp.MustCompile(`(?i)(?:无需|不要|不必|不得|do not |don't )\s*(?:读取|引用|参考|read|cite|use)`)
	mergeReports    = regexp.MustCompile(`(?i)合并|合成|汇成|整合为|合为|\b(?:merge|combine|consolidate)\b`)
	separateReports = regexp.MustCompile(`(?i)分别|各自|各一份|\b(?:separately|independently|each)\b`)
	continuation    = regexp.MustCompile(`(?i)^(?:(?:然后|并|再|then\s+)?(?:在(?:此|该|原)(?:报告|表)(?:上|中)|向(?:其中|该报告)|添加|纳入|追加|新增|add\b|extend it\b|update it\b))`)
	explicitOutput  = regexp.MustCompile(`(?i)(?:保存为|输出为|另存为|交付文件|save as|output)\s*[:：=]?\s*([^\s，。；,;]+\.(?:md|txt))\b`)
)

func parseReportRequirements(request string) reportRequirements {
	var plan reportRequirements
	if m := namedPrimary.FindStringSubmatch(request); m != nil {
		plan.Primary = m[1]
	}
	request = newSourceAction.ReplaceAllString(request, "；$1")
	var parts []string
	for _, s := range requestBreak.Split(request, -1) {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if len(parts) > 0 && len(RelatedTasks(s)) == 0 && continuation.MatchString(s) && reportObject.MatchString(parts[len(parts)-1]) {
			parts[len(parts)-1] += " " + s
		} else {
			parts = append(parts, s)
		}
	}
	for _, part := range parts {
		ids := RelatedTasks(part)
		if len(ids) == 0 || noRead.MatchString(part) {
			continue
		}
		if artifactObject.MatchString(part) && !mergeReports.MatchString(part) {
			// A subsequent, unrelated output in the same sentence does not
			// transform a program reference into a report reference.
			head, _, _ := strings.Cut(strings.ReplaceAll(part, "，", ","), ",")
			if artifactObject.MatchString(head) && !reportObject.MatchString(head) {
				continue
			}
		}
		if !reportObject.MatchString(part) {
			if artifactObject.MatchString(part) || !reportRequest.MatchString(part) {
				continue
			}
		}
		clause := noUpdate.ReplaceAllString(unrelatedUpdate.ReplaceAllString(part, ""), "")
		merged := mergeReports.MatchString(clause)
		extend := merged || updateReport.MatchString(clause)
		separate := separateReports.MatchString(part)
		if extend && len(ids) > 1 && (!merged && !separate || merged && separate) {
			plan.Unclear = "specify whether linked reports need one merged output or separate updates"
			continue
		}
		group := reportGroup{Sources: ids, Extend: extend, Clause: clause, Items: addedItems(clause)}
		if m := explicitOutput.FindStringSubmatch(part); m != nil && extend {
			group.Output = m[1]
		}
		if extend && len(ids) > 1 && separate {
			for _, id := range ids {
				g := group
				g.Sources = []int64{id}
				plan.Groups = append(plan.Groups, g)
			}
		} else {
			plan.Groups = append(plan.Groups, group)
		}
	}
	if len(plan.Groups) == 1 && plan.Groups[0].Extend && plan.Groups[0].Output == "" {
		plan.Groups[0].Output = plan.Primary
	}
	return plan
}

func (p reportRequirements) sources() []int64 {
	var ids []int64
	for _, g := range p.Groups {
		for _, id := range g.Sources {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}
