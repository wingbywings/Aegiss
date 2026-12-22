package runstore

import (
	"slices"
	"testing"
)

func TestReportRequirements(t *testing.T) {
	for _, tc := range []struct {
		input   string
		sources []int64
		updates int
		unclear bool
	}{
		{"本期报告包含新增/关闭市场。补充背景与复用要求：请读取 source_task=2 的发布成果，优先查看 id=1 和 id=3 (tool.zip)。该交付包汇集任务 #1 的监控程序。", nil, 0, false},
		{"结合任务#2的智能机器人对比任务的报告，新添加skydive机器人的评估", []int64{2}, 1, false},
		{"参考任务 #2 的报告，不要修改原报告。补充背景说明。", []int64{2}, 0, false},
		{"Read task #1 report. Do not update the old report.", []int64{1}, 0, false},
		{"Read task #1 report. Add SkyDive to it.", []int64{1}, 1, false},
		{"参考任务 #1 的报告。在该报告中纳入 SkyDive", []int64{1}, 1, false},
		{"更新任务#2的报告添加 Dots；更新任务#1的报告添加 Cue", []int64{2, 1}, 2, false},
		{"Merge task #2 and task #1 reports into one report", []int64{2, 1}, 1, false},
		{"分别更新任务#1与任务#2的报告", []int64{1, 2}, 2, false},
		{"更新任务#1和任务#2的报告", nil, 0, true},
		{"无需读取任务#1的报告", nil, 0, false},
		{"复用任务#2的程序，生成本期报告并统计新增市场", nil, 0, false},
		{"读取任务#1的报告，更新任务#2的报告添加 SkyDive", []int64{1, 2}, 1, false},
	} {
		p := parseReportRequirements(tc.input)
		n := 0
		for _, g := range p.Groups {
			if g.Extend {
				n++
			}
		}
		if !slices.Equal(p.sources(), tc.sources) || n != tc.updates || (p.Unclear != "") != tc.unclear {
			t.Errorf("%s => %+v", tc.input, p)
		}
	}
}
