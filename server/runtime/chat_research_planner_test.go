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
		Subjects:      []string{"Tool A"},
		Metrics:       []string{"Monthly price"},
		UserConfirmed: false,
	}); err == nil {
		t.Fatal("expected confirmation guard")
	}

	// Confirmed creation creates series, period 1 task (paused), and schedule plan.
	paused := false
	created, err := api.runResearchPlannerTool(ctx, p.Project, conv.ID, "create_research_series", researchPlannerArgs{
		Title:           "Confirmed Series",
		Subjects:        []string{"Tool A", "Tool B"},
		Metrics:         []string{"Monthly price (USD)"},
		Sources:         []string{"https://example.org/pricing"},
		Instructions:    "Check official pages",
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
	if cm["enable_when_ready"] != true || cm["schedule_configured"] != true {
		t.Fatalf("unexpected create result: %#v", cm)
	}
}
