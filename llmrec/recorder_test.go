package llmrec

import (
	"context"
	"errors"
	"io"
	"iter"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
)

type stubProvider struct {
	streamEvents []llm.StreamEvent
	streamErr    error
	completeMsg  llm.Message
	completeStop string
	completeUse  llm.Usage
	completeErr  error
}

func (s *stubProvider) Stream(ctx context.Context, _ llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		if capt := CaptureFrom(ctx); capt != nil {
			capt.SetRequest(`{"wire":"req"}`)
			rc := capt.TeeResponse(200, io.NopCloser(strings.NewReader("data: hello\n\n")))
			_, _ = io.ReadAll(rc)
			_ = rc.Close()
		}
		for _, ev := range s.streamEvents {
			if !yield(ev, nil) {
				return
			}
		}
		if s.streamErr != nil {
			yield(llm.StreamEvent{}, s.streamErr)
		}
	}
}

func (s *stubProvider) Complete(ctx context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	if capt := CaptureFrom(ctx); capt != nil {
		capt.SetRequest(`{"wire":"complete"}`)
	}
	return s.completeMsg, s.completeStop, s.completeUse, s.completeErr
}

func TestRecorderStreamAndAttribution(t *testing.T) {
	stub := &stubProvider{
		streamEvents: []llm.StreamEvent{
			{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 11}},
			{Type: llm.SETextDelta, Text: "ok"},
			{Type: llm.SEMessageDelta, Usage: llm.Usage{InputTokens: 11, OutputTokens: 3}},
			{Type: llm.SEMessageStop},
		},
	}
	var got []RecordEntry
	rec := Wrap(stub, "gpt-test", "primary", "enabled", "high", func() bool { return true }, func(_ context.Context, entry RecordEntry) {
		got = append(got, entry)
	})
	if !IsWrapped(rec) {
		t.Fatal("expected IsWrapped to report true")
	}

	ctx := transcript.WithSessionID(context.Background(), "exp42-worker-i9")
	ctx = WithAttribution(ctx, Attribution{ProjectID: 7, RunID: 99})
	for _, err := range rec.Stream(ctx, llm.CompletionRequest{Messages: []llm.Message{llm.UserText("hi")}}) {
		if err != nil {
			t.Fatalf("unexpected stream error: %v", err)
		}
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 record, got %d", len(got))
	}
	e := got[0]
	if e.ProjectID != 7 || e.RunID != 99 || e.Worker != "worker" || e.ProfileName != "primary" || e.Model != "gpt-test" {
		t.Fatalf("unexpected attribution/meta: %+v", e)
	}
	if e.Usage.InputTokens != 11 || e.Usage.OutputTokens != 3 {
		t.Fatalf("unexpected usage: %+v", e.Usage)
	}
	if !strings.Contains(e.RequestBody, `"thinking_type":"enabled"`) || !strings.Contains(e.ResponseBody, `"ok"`) {
		t.Fatalf("unexpected bodies: req=%s resp=%s", e.RequestBody, e.ResponseBody)
	}
	if e.Capture == nil || e.Capture.RawRequest() != `{"wire":"req"}` || !strings.Contains(e.Capture.RawResponse(), "data: hello") {
		t.Fatalf("expected raw wire capture, got req=%q resp=%q", e.Capture.RawRequest(), e.Capture.RawResponse())
	}
}

func TestRecorderDisabledSkipsCaptureAndSink(t *testing.T) {
	stub := &stubProvider{completeMsg: llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("pong")}}}
	called := 0
	rec := Wrap(stub, "m", "p", "", "", func() bool { return false }, func(_ context.Context, _ RecordEntry) {
		called++
	})
	msg, _, _, err := rec.Complete(context.Background(), llm.CompletionRequest{})
	if err != nil || msg.Text() != "pong" {
		t.Fatalf("err=%v msg=%v", err, msg)
	}
	if called != 0 {
		t.Fatalf("expected sink not called when disabled, got %d", called)
	}
}

func TestRecorderCompleteCapturesErrorAndWorkerOverride(t *testing.T) {
	wantErr := errors.New("upstream 502")
	stub := &stubProvider{completeErr: wantErr}
	var got RecordEntry
	rec := Wrap(stub, "m", "p", "", "", nil, func(_ context.Context, entry RecordEntry) {
		got = entry
	})
	ctx := WithWorker(transcript.WithSessionID(context.Background(), "exp1-planner"), "judge")
	_, _, _, err := rec.Complete(ctx, llm.CompletionRequest{})
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected %v, got %v", wantErr, err)
	}
	if !errors.Is(got.Err, wantErr) || got.Worker != "judge" {
		t.Fatalf("expected error and worker override, got %+v", got)
	}
}

func TestParseSession(t *testing.T) {
	cases := []struct {
		sid        string
		wantTask   string
		wantWorker string
	}{
		{"exp12-planner", "12", "planner"},
		{"exp12-worker-i3", "12", "worker"},
		{"exp9-mainagent", "9", "mainagent"},
		{"conv-5", "5", "chat"},
		{"other", "", ""},
	}
	for _, tc := range cases {
		taskID, worker := ParseSession(tc.sid)
		if taskID != tc.wantTask || worker != tc.wantWorker {
			t.Errorf("ParseSession(%q) = (%q, %q), want (%q, %q)", tc.sid, taskID, worker, tc.wantTask, tc.wantWorker)
		}
	}
}
