package execution

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/guard"
	"github.com/wingbywings/Aegiss/internal/intercept"
)

func TestApprovalRegression(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetInitialPassword(ctx, []byte("fixture")))
	a, err := s.CreateProject(ctx, "A", "rules-a")
	must(err)
	must(intercept.EnsureBuiltinApprovalRules(ctx, s))
	first, err := s.ListApprovalRules(ctx)
	must(err)
	if len(first) != len(intercept.BuiltinApprovalRules()) {
		t.Fatal(len(first))
	}
	must(s.DeleteApprovalRule(ctx, first[0].ID))
	must(intercept.EnsureBuiltinApprovalRules(ctx, s))
	second, err := s.ListApprovalRules(ctx)
	must(err)
	if len(second) != len(first)-1 {
		t.Fatal("resurrected deleted rule")
	}
	_, err = s.SaveApprovalRule(ctx, &db.ApprovalRule{Name: "global", ToolPattern: "Read", Enabled: true, Action: "ask", Message: "confirm file", TimeoutAction: "deny"})
	must(err)
	coord := intercept.NewCoordinator(s, 100*time.Millisecond, nil)
	raw := []byte(`{"path":"report"}`)
	d := coord.Evaluate(ctx, "Read", raw)
	if d.Action != "ask" || d.Reason != "confirm file" {
		t.Fatal(d)
	}
	var id int64
	testCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	sub := intercept.WithContextInfo(testCtx, intercept.ContextInfo{ProjectID: a.ID, EmitActivity: func(act db.Activity) {
		var data struct {
			ID int64 `json:"request_id"`
		}
		must(json.Unmarshal([]byte(act.Detail), &data))
		id = data.ID
		_, err := coord.Resolve(ctx, id, true, "early")
		must(err)
	}})
	traced, trace := intercept.WithTrace(sub, "read", nil)
	trace.Start("call", "Read", raw)
	if block, msg, _ := guard.New(coord, nil).PreToolUse(traced, "Read", raw); block {
		t.Fatal(msg)
	}
	trace.Complete("call", "result", false)
	trace.Finish()
	if _, err := coord.Resolve(ctx, id, false, "late"); !errors.Is(err, db.ErrApprovalAlreadyDecided) {
		t.Fatal(err)
	}
	row, err := s.GetApprovalRequest(ctx, id)
	must(err)
	if row.Status != "approved" || row.Audit.Output != "result" || row.Audit.ExecutionStatus != "succeeded" || row.DecisionSource != "manual" {
		t.Fatalf("%+v %+v", row, row.Audit)
	}
	page, err := s.ApprovalHistory(ctx, db.ApprovalFilter{Project: a.ID, Query: "REPORT", Source: "manual", Size: 1})
	must(err)
	if page.Total != 1 || page.Pending != 0 || len(page.Items) != 1 || page.Items[0].Audit != nil {
		t.Fatal(page)
	}
	for _, auto := range []bool{false, true} {
		coord.SetTimeoutConfig(5*time.Millisecond, auto)
		ok, _ := coord.HandleAsk(ctx, intercept.Decision{Action: "ask"}, "Read", raw)
		if ok != auto {
			t.Fatal(auto, ok)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	canceled = intercept.WithContextInfo(canceled, intercept.ContextInfo{EmitActivity: func(db.Activity) { cancel() }})
	if ok, _ := coord.HandleAsk(canceled, d, "Read", raw); ok {
		t.Fatal("allowed cancelled request")
	}
	cfg := intercept.DefaultConfig()
	cfg.Judge.Enabled = true
	cfg.Judge.RetryCount = 0
	cfg.Tools = "Read,Bash,Write"
	must(coord.SaveConfig(ctx, cfg))
	calls := 0
	coord.Reviewer = func(ctx context.Context, c intercept.JudgeConfig, in intercept.ReviewInput) (intercept.Decision, error) {
		calls++
		if strings.Contains(string(in.Arguments), "hidden") {
			t.Fatal("secret exposed")
		}
		return intercept.Decision{Action: "allow", Reason: "test", InputTokens: 42}, nil
	}
	redactions := 0
	coord.Redact = func(ctx context.Context, id int64) (func(string) string, error) {
		redactions++
		return func(s string) string { return strings.ReplaceAll(s, "hidden", "***") }, nil
	}
	h := guard.New(coord, nil)
	scoped := intercept.WithContextInfo(ctx, intercept.ContextInfo{ProjectID: a.ID})
	if block, _, _ := h.PreToolUse(scoped, "Write", []byte(`{"content":"DROP TABLE fixture"}`)); !block || calls != 0 {
		t.Fatal("model overrode rule")
	}
	if block, _, _ := h.PreToolUse(scoped, "Other", raw); block || calls != 0 || redactions != 1 {
		t.Fatal("tool scope")
	}
	if block, msg, _ := h.PreToolUse(scoped, "Write", []byte(`{"content":"hidden"}`)); block || calls != 1 {
		t.Fatal(msg, calls)
	}
	page, err = s.ApprovalHistory(ctx, db.ApprovalFilter{Project: a.ID, Source: "model", Size: 10})
	must(err)
	if page.Total != 1 {
		t.Fatal(page)
	}
	item, err := s.GetApprovalRequest(ctx, page.Items[0].ID)
	must(err)
	buf, _ := json.Marshal(item)
	if strings.Contains(string(buf), "hidden") || item.Audit.InputTokens != 42 || item.Audit.EffectiveAction != "allow" {
		t.Fatal(string(buf))
	}
	u, err := s.ApprovalJudgeUsage(ctx)
	must(err)
	if u.InputTokens != 42 || u.Calls != 1 {
		t.Fatal(u)
	}
	cfg.Judge.IncompleteScriptAction = "ask"
	must(coord.SaveConfig(ctx, cfg))
	if verdict := coord.Judge(ctx, "Bash", []byte(`{"command":"python missing.py"}`)); verdict.Action != "ask" {
		t.Fatal(verdict)
	}
	coord.Reviewer = nil
	if verdict := coord.Judge(ctx, "Write", raw); verdict.Action != "ask" {
		t.Fatal(verdict)
	}
}

func TestApprovalDeferredSingleDecision(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	coord := intercept.NewCoordinator(s, time.Second, nil)
	for _, r := range []*db.ApprovalRule{
		{Name: "ask once", ToolPattern: "*", Action: "ask", Enabled: true},
		{Name: "deny concrete", ToolPattern: "mcp__test__write", ArgPattern: "blocked", Action: "deny", Enabled: true, Priority: 1},
	} {
		if _, err := s.SaveApprovalRule(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	count := 0
	ctx = intercept.WithContextInfo(ctx, intercept.ContextInfo{EmitActivity: func(event db.Activity) {
		count++
		var body struct {
			ID int64 `json:"request_id"`
		}
		if err := json.Unmarshal([]byte(event.Detail), &body); err != nil || event.Tool != "mcp__test__write" {
			t.Fatal(event, err)
		}
		if _, err := coord.Resolve(ctx, body.ID, true, "approved once"); err != nil {
			t.Fatal(err)
		}
	}})
	h := guard.New(coord, nil)
	for _, value := range []string{"blocked", "ok"} {
		raw, _ := json.Marshal(map[string]any{"tool_name": "mcp__test__write", "params": map[string]string{"value": value}})
		b, msg, _ := h.PreToolUse(ctx, "ExecuteExtraTool", raw)
		if b != (value == "blocked") || b && count != 0 || !b && count != 1 {
			t.Fatalf("value=%s blocked=%v count=%d reason=%s", value, b, count, msg)
		}
	}
}
