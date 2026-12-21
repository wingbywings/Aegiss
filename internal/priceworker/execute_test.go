package priceworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
)

type fixture struct {
	llm.Provider
	text  string
	delay bool
}

func (f fixture) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	if f.delay {
		<-ctx.Done()
		return llm.Message{}, "", llm.Usage{}, ctx.Err()
	}
	if len(req.Tools) > 0 || req.MaxTokens != MaxOutput || len(req.Messages) != 1 {
		return llm.Message{}, "", llm.Usage{}, errors.New("budget or scope mismatch")
	}
	return llm.Message{Role: "assistant", Content: []llm.ContentBlock{llm.TextBlock(f.text)}}, "end_turn", llm.Usage{InputTokens: 100, OutputTokens: 25}, nil
}
func sample(backend string) Job {
	a, b := int64(100), int64(125)
	return Job{Backend: backend, Currency: "USD", Rows: []Row{{"alpha", &a, &b}, {"beta", &b, &a}, {"gamma", &a, &a}}}
}

const valid = `[{"id":"alpha","delta":25},{"id":"beta","delta":-25},{"id":"gamma","delta":0}]`

func TestM4Contract(t *testing.T) {
	j := sample(Native)
	for _, bad := range []string{"done", "[]", valid + "[]", `[{"id":"alpha","delta":25,"receipt_ids":[5]}]`, `[{"id":"alpha","delta":25},{"id":"beta","delta":25},{"id":"gamma","delta":0}]`, `[{"id":"alpha","delta":25},{"id":"beta","delta":-25},{"id":"gamma"}]`} {
		if _, err := j.Verify(bad); err == nil {
			t.Fatal(bad)
		}
	}
	for _, input := range []string{`[{"id":"a","after":0}]`, `[{"id":"../x","before":0,"after":1}]`, `[{"id":"a","before":0,"after":1},{"id":"a","before":0,"after":1}]`} {
		j.Rows = nil
		if err := json.Unmarshal([]byte(input), &j.Rows); err != nil {
			t.Fatal(err)
		}
		if j.Validate() == nil {
			t.Fatal(input)
		}
	}
	j = sample(Native)
	var r Result
	got, err := Run(t.Context(), j, "", fixture{text: valid}, &r)
	if err != nil || got != valid || r.Calls != 1 {
		t.Fatal(got, err, r)
	}
}
func TestM4ClaudeCLI(t *testing.T) {
	bin := os.Getenv("AEGISS_TEST_CLAUDE_BIN")
	if bin == "" {
		t.Skip("set AEGISS_TEST_CLAUDE_BIN to exercise the installed Claude Code CLI")
	}
	j := sample(Claude)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	var r Result
	got, err := Run(ctx, j, bin, fixture{text: valid}, &r)
	if err != nil || got != valid || r.Calls != 1 {
		t.Fatal(got, err, r)
	}
	short, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	if _, err = Run(short, j, bin, fixture{delay: true}, &Result{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestM4Bridge(t *testing.T) {
	j := sample(Claude)
	r := &Result{}
	s := session{prompt: j.Prompt(), provider: fixture{text: valid}, result: r}
	call := func(key, prompt string, tools []string, want int) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"max_tokens": MaxOutput, "messages": []llm.Message{llm.UserText(prompt)}, "tools": tools, "stream": true})
		req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(raw))
		req.Header.Set("X-Api-Key", key)
		rec := httptest.NewRecorder()
		s.serveModel(t.Context(), "key", rec, req)
		if rec.Code != want {
			t.Fatalf("got %d want %d", rec.Code, want)
		}
	}
	call("bad", s.prompt, nil, 404)
	call("key", s.prompt, []string{"Bash"}, 400)
	call("key", "unexpected content", nil, 400)
	if r.Calls != 0 {
		t.Fatal("unapproved message reached model")
	}
	call("key", s.prompt, nil, 200)
	call("key", s.prompt, nil, 400)
	if r.Calls != 1 {
		t.Fatal(r)
	}
	var buf limitedOutput
	if _, err := buf.Write(make([]byte, (128<<10)+1)); err == nil {
		t.Fatal("unbounded output")
	}
}
