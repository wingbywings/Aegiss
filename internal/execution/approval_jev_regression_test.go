package execution

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/guard"
	"github.com/wingbywings/Aegiss/internal/intercept"
	"github.com/wingbywings/Aegiss/internal/intercept/jev"
)

func TestJevRedactionBeforeTrimmingAndAudit(t *testing.T) {
	ctx, store := openStage1TestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(store.SetInitialPassword(ctx, []byte("fixture")))
	p, err := store.CreateProject(ctx, "review", "fixture")
	must(err)
	v, err := credential.FromKey(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 32))))
	must(err)
	const marker = "MARKER-BOUNDARY-FIXTURE"
	_, err = store.CreateCredential(ctx, v, p.ID, "Fixture", "http.bearer", []byte(marker), "seed")
	must(err)
	c := intercept.NewCoordinator(store, 0, nil)
	c.Redact = func(ctx context.Context, id int64) (func(string) string, error) {
		return store.ProjectTextRedactor(ctx, v, id)
	}
	cfg := intercept.DefaultConfig()
	cfg.Judge.Enabled = true
	cfg.Judge.Jev = true
	cfg.Judge.FailAction = "allow"
	cfg.Judge.RetryCount = 0
	must(c.SaveConfig(ctx, cfg))
	received := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		received <- string(b)
		io.WriteString(w, `{"answers":{"decision":{"type":"choice","choice":"allow","confidence":0.951234,"probabilities":{"allow":0.96,"ask":0.02,"deny":0.02}}}}`)
	}))
	defer srv.Close()
	j := jev.Config{BaseURL: srv.URL, APIKey: "dummy"}
	c.Reviewer = func(ctx context.Context, cfg intercept.JudgeConfig, in intercept.ReviewInput) (intercept.Decision, error) {
		d, _, err := j.ReviewWithUsage(ctx, in, cfg.Prompt, cfg.ConfidenceThreshold, 0)
		return d, err
	}
	boundary := func(n int) string { return strings.Repeat("a", n-8) + marker + "extra" }
	ctx = intercept.WithTraceCoordinator(intercept.WithContextInfo(ctx, intercept.ContextInfo{ProjectID: p.ID}), c)
	traced, trace := intercept.WithTrace(ctx, boundary(32<<10), []db.InterceptContextEntry{{Kind: "text", Text: boundary(8 << 10)}})
	defer trace.Finish()
	hidden := []byte(`{"nested":{"MARKER-BOUNDARY-FIXTURE":"safe"}}`)
	trace.Start("secret", "Read", hidden)
	clean, tool, args, d, err := c.Assess(intercept.WithCall(traced, "Read", hidden), "Read", hidden)
	must(err)
	if d.Action != "ask" || d.Failure != "sensitive_argument_key" || len(received) != 0 || d.JevRequest != "" {
		t.Fatal("sensitive key forwarded", d.Action, d.Failure)
	}
	d.Action = "deny"
	must(c.LogDecision(clean, d, tool, args))
	checkLast := func() *db.ApprovalRequest {
		page, err := store.ApprovalHistory(ctx, db.ApprovalFilter{Project: p.ID, Size: 10})
		must(err)
		row, err := store.GetApprovalRequest(ctx, page.Items[0].ID)
		must(err)
		b, err := json.Marshal(row)
		must(err)
		if strings.Contains(string(b), "MARKER-") {
			t.Fatal("marker retained in stored audit")
		}
		return row
	}
	checkLast()
	bg := intercept.WithReviewContext(traced, t.TempDir(), intercept.ReviewBackground{Source: "user_message", Text: boundary(4000)})
	_, _, _, d, err = c.Assess(bg, "Read", []byte("{}"))
	must(err)
	if len(received) != 1 || strings.Contains(<-received, "MARKER-") || d.Action != "ask" {
		t.Fatal("background boundary", d.Action)
	}
	raw := []byte(`{"value":"MARKER-BOUNDARY-FIXTURE"}`)
	trace.Start("ok", "Read", raw)
	if block, why, _ := guard.New(c, nil).PreToolUse(traced, "Read", raw); block {
		t.Fatal(why)
	}
	if len(received) != 1 || strings.Contains(<-received, "MARKER-") {
		t.Fatal("value leak")
	}
	trace.Complete("ok", boundary(64<<10), false)
	audit := checkLast().Audit
	if !audit.OutputTruncated || audit.JevVerdict == nil || audit.JevVerdict.Confidence != 0.951234 || audit.ExecutionStatus != "succeeded" {
		t.Fatal("missing structured audit or output")
	}
}

func TestJevFailurePriorityAndLocalAccounting(t *testing.T) {
	ctx, store := openStage1TestStore(t)
	c := intercept.NewCoordinator(store, 0, nil)
	cfg := intercept.DefaultConfig()
	cfg.Judge.Enabled = true
	cfg.Judge.Jev = true
	cfg.Judge.RetryCount = 1
	cfg.Judge.RetryIntervalMS = 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	j := jev.Config{BaseURL: srv.URL, APIKey: "dummy"}
	c.Reviewer = func(ctx context.Context, cfg intercept.JudgeConfig, in intercept.ReviewInput) (intercept.Decision, error) {
		d, _, err := j.ReviewWithUsage(ctx, in, cfg.Prompt, cfg.ConfidenceThreshold, 0)
		d.Failure = "jev_http_503"
		return d, err
	}
	for _, tc := range []struct{ fail, input, want string }{
		{"allow", `{"command":"echo sample"}`, "allow"},
		{"allow", `{"command":"python missing.py"}`, "ask"},
		{"allow", `{"command":"echo ` + strings.Repeat("x", 25000) + `"}`, "ask"},
		{"deny", `{"command":"python missing.py"}`, "deny"},
		{"ask", `{"command":"echo sample"}`, "ask"},
	} {
		cfg.Judge.FailAction = tc.fail
		if err := c.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		d := c.Judge(ctx, "Bash", []byte(tc.input))
		if d.Attempts != 2 || d.Action != tc.want || d.Phase != "response" {
			t.Fatal(tc.fail, d.Attempts, d.Action, d.Phase)
		}
	}
	cfg.Judge.FailAction = "allow"
	if err := c.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	c.Reviewer = func(context.Context, intercept.JudgeConfig, intercept.ReviewInput) (intercept.Decision, error) {
		return intercept.Decision{Phase: "local", Failure: "key_missing"}, errors.New("missing")
	}
	d := c.Judge(ctx, "Read", []byte("{}"))
	if d.Attempts != 1 || d.Action != "ask" {
		t.Fatal(d)
	}
	usage, err := store.ApprovalJudgeUsage(ctx)
	if err != nil || usage.Attempts != 11 || usage.LocalFailures != 1 || usage.Measured != 10 || usage.Failures != 10 || usage.Responses != 10 || usage.Started != 10 {
		t.Fatal(usage, err)
	}
}
