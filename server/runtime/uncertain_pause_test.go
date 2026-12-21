package runtimeapi

import (
	"strings"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestUncertainPauseNoticeListsReasonAndFiles(t *testing.T) {
	exp := &db.Exploration{Goal: "完成第一期研究报告", OutputLocale: "zh"}
	summary, detail := buildUncertainPauseNotice(exp, []uncertainCheckItem{{
		ReceiptID: 2467,
		IntentID:  538,
		Owner:     "work#2",
		Tool:      "Bash",
		State:     "unknown",
		Command:   "cd /workspace/i538 && python3 fetch.py && cat /workspace/i538/raw_ext/external/fetch_log.json",
		Files:     []string{"i538", "i538/raw_ext/external/fetch_log.json"},
	}}, "timeout", 20*time.Minute)
	if !strings.Contains(summary, "结果未确认") {
		t.Fatalf("summary = %q", summary)
	}
	for _, want := range []string{"执行时限", "回执 #2467", "意图 #538", "fetch_log.json", "主对话"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail missing %q:\n%s", want, detail)
		}
	}
}

func TestExtractCheckFilesFromBashCommand(t *testing.T) {
	files := extractCheckFiles("Bash", "abc", `cd /workspace/i538 && python3 - <<'EOF'
RAW=pathlib.Path('raw_ext/external')
fn=RAW/'hltv_results.html'
EOF
cat /workspace/i538/raw_ext/external/fetch_log.json`)
	joined := strings.Join(files, ",")
	if !strings.Contains(joined, "i538/raw_ext/external/fetch_log.json") {
		t.Fatalf("files = %#v", files)
	}
}

func TestInspectableInterruptNoticeKeepsPlannerInControl(t *testing.T) {
	exp := &db.Exploration{Goal: "完成第一期研究报告", OutputLocale: "zh"}
	summary, detail := buildInspectableInterruptNotice(exp, []uncertainCheckItem{{
		ReceiptID: 2575,
		IntentID:  531,
		Owner:     "work#1",
		Tool:      "Bash",
		State:     "unknown",
		Command:   "grep ALL_DONE /workspace/i531/work/fetch_all2.log",
		Files:     []string{"i531/work/fetch_all2.log"},
	}}, "timeout", 20*time.Minute)
	if !strings.Contains(summary, "无需人工恢复") {
		t.Fatalf("summary = %q", summary)
	}
	for _, want := range []string{"执行时限", "回执 #2575", "fetch_all2.log", "unknown"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail missing %q:\n%s", want, detail)
		}
	}
	if strings.Contains(detail, "主对话") {
		t.Fatalf("inspectable notice asked for operator resume:\n%s", detail)
	}
}

func TestMatchToolUsePrefersNearestCommand(t *testing.T) {
	started := time.Date(2026, 12, 21, 1, 5, 55, 0, time.UTC)
	got := matchToolUse([]db.Activity{
		{Tool: "Bash", Detail: `{"command":"echo earlier"}`, CreatedAt: started.Add(-20 * time.Second)},
		{Tool: "Bash", Detail: `{"command":"python3 fetch_hltv.py"}`, CreatedAt: started.Add(10 * time.Millisecond)},
	}, db.UncertainReceipt{ExecutionReceipt: db.ExecutionReceipt{Tool: "Bash", Started: started}})
	if got != "python3 fetch_hltv.py" {
		t.Fatalf("command = %q", got)
	}
}
