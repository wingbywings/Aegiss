package runtimeapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func TestResearchPlannerChatAndTools(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	otherProj, err := s.CreateProject(ctx, "other-domain", "other")
	if err != nil {
		t.Fatal(err)
	}
	otherTask, err := s.CreateExploration(ctx, otherProj.ID, nil, "secret task", "secret goal", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	engine := execution.Engine{
		Store:       s,
		DataDir:     dataDir,
		LLMLimiters: execution.NewLimiterCache(),
		ProjectRedactor: func(_ context.Context, id int64) (func(string) string, error) {
			return func(v string) string { return strings.ReplaceAll(v, "SECRET_TOKEN", "[REDACTED]") }, nil
		},
	}
	live := NewLiveEngine(s, engine, nil)
	defer live.Shutdown()
	api := &aegissAPI{store: s, engine: engine, live: live, dataDir: dataDir, appCtx: ctx}
	h := NewAegissHandler(engine, "test", nil, ResourceBindings{Live: live})

	digest := sha256.Sum256([]byte("rp-session"))
	if err := s.SaveSession(ctx, digest[:], time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	// Custom chat agent cannot reuse research_planner key.
	if _, err := s.SaveChatAgent(ctx, p.Project, db.ChatAgent{Key: "research_planner", Name: "bad", Prompt: "bad"}, true); err == nil {
		t.Fatal("expected reserved key error")
	}

	// research_planner conversation requires a domain.
	if _, err := s.CreateConversation(ctx, nil, "research_planner", "no domain", nil); err == nil {
		t.Fatal("expected error without domain")
	}
	conv, err := s.CreateConversation(ctx, &p.Project, "research_planner", "Plan research", nil)
	if err != nil || conv.AgentKind != "research_planner" || conv.AgentKey != "research_planner" {
		t.Fatalf("create conversation: %#v err=%v", conv, err)
	}

	// Role tool catalog exposes research_planner and allows global tool settings.
	r := httptest.NewRequest("GET", "/api/v1/role-models/research_planner/tools", nil)
	r.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "rp-session"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "create_research_series") || !strings.Contains(w.Body.String(), "get_domain_overview") {
		t.Fatalf("tools catalog: %d %s", w.Code, w.Body.String())
	}

	// Prepare a task file for read_task_file tests.
	tasks, err := s.ListExplorations(ctx, p.Project)
	if err != nil || len(tasks) == 0 {
		t.Fatalf("list tasks: %v %d", err, len(tasks))
	}
	taskID := tasks[0].ID
	taskRoot := api.explorationWorkspaceRoot(taskID)
	if err := os.MkdirAll(taskRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskRoot, "notes.md"), []byte("hello SECRET_TOKEN world"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Read-only overview and series queries.
	overview, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "get_domain_overview", researchPlannerArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(overview); !strings.Contains(string(raw), "research_series") || !strings.Contains(string(raw), "task_summary") {
		t.Fatalf("unexpected overview: %s", string(raw))
	}

	listed, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "list_tasks", researchPlannerArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(listed); !strings.Contains(string(raw), itoa(taskID)) || strings.Contains(string(raw), itoa(otherTask.ID)) {
		t.Fatalf("unexpected task list: %s", string(raw))
	}

	// Cross-domain task access must fail.
	if _, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "get_task_detail", researchPlannerArgs{TaskID: otherTask.ID}); err == nil {
		t.Fatal("expected cross-domain denial")
	}

	detail, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "get_task_detail", researchPlannerArgs{TaskID: taskID})
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(detail); !strings.Contains(string(raw), "notes.md") || !strings.Contains(string(raw), "graph") {
		t.Fatalf("unexpected detail: %s", string(raw))
	}

	fileRes, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "read_task_file", researchPlannerArgs{TaskID: taskID, Path: "notes.md"})
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(fileRes); strings.Contains(string(raw), "SECRET_TOKEN") || !strings.Contains(string(raw), "[REDACTED]") {
		t.Fatalf("expected redacted content: %s", string(raw))
	}

	if _, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "read_task_file", researchPlannerArgs{TaskID: taskID, Path: "../outside.txt"}); err == nil {
		t.Fatal("expected path traversal denial")
	}

	seriesList, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "list_research_series", researchPlannerArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(seriesList); !strings.Contains(string(raw), itoa(p.Series)) {
		t.Fatalf("unexpected series list: %s", string(raw))
	}

	if _, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "get_research_series", researchPlannerArgs{SeriesID: p.Series}); err != nil {
		t.Fatal(err)
	}

	// create_research_series must refuse without explicit confirmation.
	if _, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "create_research_series", researchPlannerArgs{
		Title:         "Unconfirmed",
		Objective:     "Scan markets",
		UserConfirmed: false,
	}); err == nil {
		t.Fatal("expected confirmation guard")
	}

	// Confirmed creation creates series, period 1 task (paused), and schedule plan.
	paused := false
	created, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "create_research_series", researchPlannerArgs{
		Title:           "Confirmed Series",
		Objective:       "Find arbitrage opportunities",
		DeliverableSpec: "Include YES/NO descriptions, both platform URLs, prices and net profit",
		Methodology:     "Read-only market tools only",
		RecordKey:       "pair_key",
		Sources:         []string{"https://example.org/pricing"},
		Weekly:          &db.ResearchWeek{Weekday: 1, At: "09:00"},
		DraftTimezone:   "Asia/Shanghai",
		EnableWhenReady: true,
		AutoStart:       &paused,
		UserConfirmed:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	cm := created.(map[string]any)
	newTaskID := cm["task_id"].(int64)
	exp, err := s.GetExploration(ctx, newTaskID)
	if err != nil || exp == nil || exp.Status != "paused" {
		t.Fatalf("expected paused task, got %#v err=%v", exp, err)
	}
	if cm["enable_when_ready"] != true || cm["schedule_configured"] != true || cm["advancement_mode"] != db.ResearchAdvanceAuto {
		t.Fatalf("unexpected create result: %#v", cm)
	}

	// validate_research_series returns structured issues without creating any series.
	beforeList, err := s.ListResearch(ctx, p.Project)
	if err != nil {
		t.Fatal(err)
	}
	invalidCheck, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "validate_research_series", researchPlannerArgs{
		Title:       "Bad Spec",
		Objective:   strings.Repeat("目", db.MaxResearchObjective+1),
		Methodology: strings.Repeat("长", db.MaxResearchInstructions+1),
		RecordKey:   "9bad",
		Weekly:      &db.ResearchWeek{Weekday: 1, At: "09:00"},
		Interval:    &db.ResearchInterval{Unit: "days", Every: 1, At: "09:00"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ivMap := invalidCheck.(map[string]any)
	if ivMap["valid"] != false {
		t.Fatalf("expected invalid result, got %#v", ivMap)
	}
	issueRaw, _ := json.Marshal(ivMap["issues"])
	for _, want := range []string{"objective", "methodology", "record_key", "schedule"} {
		if !strings.Contains(string(issueRaw), want) {
			t.Fatalf("expected issue for %q in %s", want, string(issueRaw))
		}
	}
	afterList, err := s.ListResearch(ctx, p.Project)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterList) != len(beforeList) {
		t.Fatalf("validate_research_series must not create series: before=%d after=%d", len(beforeList), len(afterList))
	}

	validCheck, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "validate_research_series", researchPlannerArgs{
		Title:           "Good Spec",
		Objective:       strings.Repeat("目", db.MaxResearchObjective),
		DeliverableSpec: strings.Repeat("交", db.MaxResearchDeliverable),
		Methodology:     strings.Repeat("说", db.MaxResearchInstructions),
		Weekly:          &db.ResearchWeek{Weekday: 1, At: "09:00"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if validCheck.(map[string]any)["valid"] != true {
		t.Fatalf("expected valid=true, got %#v", validCheck)
	}

	// Per-turn creation guard allows only one successful create_research_series per tool set.
	turnTools := api.researchPlannerTools(p.Project, conv.ID)
	var createToolIdx = -1
	for i, tl := range turnTools {
		if tl.Name() == "create_research_series" {
			createToolIdx = i
			break
		}
	}
	if createToolIdx < 0 {
		t.Fatal("create_research_series tool not registered")
	}
	createPayload, _ := json.Marshal(map[string]any{
		"title":          "Guarded Series",
		"subjects":       []string{"Alpha"},
		"metrics":        []string{"Latency"},
		"auto_start":     false,
		"user_confirmed": true,
	})
	firstRes, err := turnTools[createToolIdx].Call(ctx, createPayload, nil)
	if err != nil || firstRes.IsError {
		t.Fatalf("first create should succeed: err=%v res=%s", err, firstRes.Flatten())
	}
	secondRes, err := turnTools[createToolIdx].Call(ctx, createPayload, nil)
	if err != nil || !secondRes.IsError || !strings.Contains(secondRes.Flatten(), "already created in this turn") {
		t.Fatalf("second create in same turn should be blocked: err=%v res=%s", err, secondRes.Flatten())
	}
	afterGuardList, err := s.ListResearch(ctx, p.Project)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterGuardList) != len(beforeList)+1 {
		t.Fatalf("expected exactly one series created by guarded turn: before=%d after=%d", len(beforeList), len(afterGuardList))
	}

	// read_task_file must handle multi-byte Chinese UTF-8 chunk boundaries without false binary errors.
	utf8Content := strings.Repeat("中文报告内容测试ABC123\n", 80)
	if err := os.WriteFile(filepath.Join(taskRoot, "zh_report.md"), []byte(utf8Content), 0o644); err != nil {
		t.Fatal(err)
	}
	var assembled strings.Builder
	var off int64
	for {
		chunk, err := api.readTaskWorkspaceFile(ctx, p.Project, taskID, "zh_report.md", off, 170)
		if err != nil {
			t.Fatalf("read zh_report.md at offset %d: %v", off, err)
		}
		if chunk["encoding"] != "utf8" {
			t.Fatalf("expected utf8 encoding at offset %d, got %#v", off, chunk)
		}
		assembled.WriteString(chunk["content"].(string))
		next := chunk["next_offset"].(int64)
		if chunk["eof"] == true {
			break
		}
		if next <= off {
			t.Fatalf("offset did not advance: off=%d next=%d", off, next)
		}
		off = next
	}
	if assembled.String() != utf8Content {
		t.Fatalf("reassembled content mismatch: got len=%d want len=%d", len(assembled.String()), len(utf8Content))
	}

	// Real binary files containing NUL bytes must still be reported as binary.
	if err := os.WriteFile(filepath.Join(taskRoot, "blob.bin"), []byte{0x61, 0x00, 0x62, 0x63}, 0o644); err != nil {
		t.Fatal(err)
	}
	binChunk, err := api.readTaskWorkspaceFile(ctx, p.Project, taskID, "blob.bin", 0, 16)
	if err != nil || binChunk["encoding"] != "binary" {
		t.Fatalf("expected binary encoding for NUL file, got %#v err=%v", binChunk, err)
	}
}

func TestResearchSummaryPromptGuidance(t *testing.T) {
	for _, want := range []string{
		"omit all process/intermediate data",
		"final decision-useful data",
		"plain, human-friendly language",
		"separate companion report or next_period_notes",
	} {
		if !strings.Contains(researchPlannerPrompt, want) {
			t.Fatalf("researchPlannerPrompt missing %q", want)
		}
	}

	zh := composeResearchDescription(&db.ResearchBrief{}, "zh")
	for _, want := range []string{
		"省略所有过程数据",
		"独立附件报告",
		"next_period_notes",
		"最终判定有用的数据与结论",
		"通俗易懂的自然语言",
	} {
		if !strings.Contains(zh, want) {
			t.Fatalf("zh description missing %q: %s", want, zh)
		}
	}

	en := composeResearchDescription(&db.ResearchBrief{}, "en")
	for _, want := range []string{
		"omit all process/intermediate data",
		"separate workspace file",
		"next_period_notes",
		"final decision-useful data",
		"plain, human-friendly language",
	} {
		if !strings.Contains(en, want) {
			t.Fatalf("en description missing %q: %s", want, en)
		}
	}
}
