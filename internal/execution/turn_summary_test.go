package execution

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTurnSummary(t *testing.T) {
	for _, tc := range []struct{ reply, reason, kind, want string }{
		{"prefix\n```json\n" + `[{"operation":"write_text","outputs":["ok.txt"],"text":"hello secret"}]` + "\n```", "", "plan", "ok.txt · hello ***"},
		{`{"steps":[{"operation":"write_text","outputs":["candidate.txt"],"text":"private code"}]}`, "", "plan", "candidate.txt"},
		{`{"workers":[{"key":"one","goal":"核对订单","outputs":["result.csv"]}],"more":true}`, "", "delegate", "核对订单"},
		{`{"wait":"请补充资料"}`, "", "wait", "补充资料"},
		{`{"wait":"user"}`, "", "invalid", ""},
		{`{"read":["input:2"]}`, "", "read", "input:2"},
		{`{"title":"Plan","questions":["which tools"]}`, "", "brief", "which tools"},
		{`{"capability":"read","control":"limits","scenario":"work","evidence":[2]}`, "", "finding", "limits"},
		{`{"conclusion":"result","tradeoffs":"cost","limits":"scope"}`, "", "summary", "cost"},
		{`{"changes":"edited","summary":{"conclusion":"updated"}}`, "", "audit", "updated"},
		{`{"wait":"<think>private</think>"}`, "", "wait", ""},
		{`{"wait":"private","wait":"something"}`, "", "invalid", ""},
		{`{"reasoning":"private","title":"hello"}`, "", "invalid", ""},
		{"```json\nprivate-invalid\n```", "", "invalid_fence", ""},
		{"private invalid response", "", "non_json", ""},
		{"", "model_timeout", "model_timeout", ""},
		{"", "model_call_failed", "model_call_failed", ""},
		{"", "", "empty", ""},
	} {
		r := SummarizeTurn(tc.reply, tc.reason, func(s string) string { return strings.ReplaceAll(s, "secret", "***") })
		raw, _ := json.Marshal(r)
		if r.Kind != tc.kind || !strings.Contains(string(raw), tc.want) || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "secret") {
			t.Errorf("%s got %s", tc.kind, raw)
		}
	}
	r := SummarizeTurn(`{"read":["`+strings.Repeat("字", 200)+`","b","c","d"]}`, "", func(s string) string { return s })
	if len(r.Items) != 3 || r.Extra != 1 || utf8.RuneCountInString(r.Items[0]) != 161 {
		t.Fatal(r)
	}
}
