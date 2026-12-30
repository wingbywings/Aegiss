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

func TestUncertainPauseNoticeWithoutReceiptsPointsToApprovals(t *testing.T) {
	for _, tc := range []struct {
		locale, goal string
		want         []string
	}{
		{"zh", "完成第一期研究报告", []string{"「审批」", "「会话」"}},
		{"en", "Finish the report", []string{"Approvals", "Sessions"}},
	} {
		exp := &db.Exploration{Goal: tc.goal, OutputLocale: tc.locale}
		_, detail := buildUncertainPauseNotice(exp, nil, "recovery", 0)
		for _, want := range tc.want {
			if !strings.Contains(detail, want) {
				t.Fatalf("%s detail missing %q:\n%s", tc.locale, want, detail)
			}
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

func TestInspectableInterruptNoticeLocalWriteWording(t *testing.T) {
	exp := &db.Exploration{Goal: "完成脚本采集任务", OutputLocale: "zh"}
	summary, detail := buildInspectableInterruptNotice(exp, []uncertainCheckItem{{
		ReceiptID: 3001,
		IntentID:  601,
		Owner:     "work#1",
		Tool:      "Bash",
		State:     "unknown",
		Command:   "python3 scan.py > out.txt",
		Files:     []string{"out.txt"},
	}}, "worker_timeout", 20*time.Minute)
	if !strings.Contains(summary, "自动恢复") || !strings.Contains(summary, "无需人工恢复") {
		t.Fatalf("zh summary = %q", summary)
	}
	for _, want := range []string{"回执 #3001", "python3 scan.py > out.txt", "out.txt", "避免盲目重跑耗时命令"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("zh detail missing %q:\n%s", want, detail)
		}
	}

	expEN := &db.Exploration{Goal: "Run local scan script", OutputLocale: "en"}
	summaryEN, detailEN := buildInspectableInterruptNotice(expEN, []uncertainCheckItem{{
		ReceiptID: 3002,
		IntentID:  602,
		Owner:     "work#1",
		Tool:      "Write",
		State:     "unknown",
		Target:    "report.md",
		Files:     []string{"report.md"},
	}}, "worker_timeout", 20*time.Minute)
	if !strings.Contains(summaryEN, "recover automatically") {
		t.Fatalf("en summary = %q", summaryEN)
	}
	if !strings.Contains(detailEN, "report.md") || !strings.Contains(detailEN, "instead of blindly re-running slow commands") {
		t.Fatalf("en detail unexpected:\n%s", detailEN)
	}
}

func TestWorkerTimeoutStreakCircuitBreaker(t *testing.T) {
	ctx, store := openRuntimeTestStore(t)
	if err := store.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := store.CreateProject(ctx, "streak", "streak")
	if err != nil {
		t.Fatal(err)
	}
	exp, err := store.CreateExploration(ctx, p.ID, nil, "", "long task", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	g := store.ExplorationGraph(exp.ID)
	le := &LiveEngine{store: store}
	rt := &expRuntime{ctx: ctx}

	t.Setenv("AEGISS_WORKER_TIMEOUT_STREAK_LIMIT", "")
	if tripped, _ := le.recordWorkerOutcomeForStreak(rt, exp.ID, db.StateIntentExhausted, "worker_timeout"); tripped {
		t.Fatal("should not trip on timeout 1")
	}
	if tripped, _ := le.recordWorkerOutcomeForStreak(rt, exp.ID, db.StateIntentExhausted, "worker_timeout"); tripped {
		t.Fatal("should not trip on timeout 2")
	}
	// Adding a new confirmed fact resets progress streak to 1.
	if _, err := g.AddNode(ctx, db.NodeKindFact, map[string]any{"summary": "partial", "confidence": "observed", "evidence": "log"}, 0, db.StateFactConfirmed, "work#1"); err != nil {
		t.Fatal(err)
	}
	if tripped, _ := le.recordWorkerOutcomeForStreak(rt, exp.ID, db.StateIntentExhausted, "worker_timeout"); tripped {
		t.Fatal("new confirmed fact should have reset streak")
	}
	// Completing an intent resets streak to 0.
	if tripped, _ := le.recordWorkerOutcomeForStreak(rt, exp.ID, db.StateIntentDone, ""); tripped {
		t.Fatal("done should never trip")
	}
	for i := 1; i <= 2; i++ {
		if tripped, _ := le.recordWorkerOutcomeForStreak(rt, exp.ID, db.StateIntentExhausted, "worker_timeout"); tripped {
			t.Fatalf("should not trip on timeout %d after reset", i)
		}
	}
	if tripped, limit := le.recordWorkerOutcomeForStreak(rt, exp.ID, db.StateIntentExhausted, "worker_timeout"); !tripped || limit != 3 {
		t.Fatalf("expected trip on timeout 3 (limit=3), got tripped=%v limit=%d", tripped, limit)
	}
	// Disabled via 0.
	t.Setenv("AEGISS_WORKER_TIMEOUT_STREAK_LIMIT", "0")
	for range 5 {
		if tripped, _ := le.recordWorkerOutcomeForStreak(rt, exp.ID, db.StateIntentExhausted, "worker_timeout"); tripped {
			t.Fatal("should never trip when AEGISS_WORKER_TIMEOUT_STREAK_LIMIT=0")
		}
	}
}
