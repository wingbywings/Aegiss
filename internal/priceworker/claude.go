package priceworker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/wingbywings/Aegiss/internal/workerproc"
)

// This identifier belongs to the local Claude Code protocol. The server
// selects the real provider and prices independently from the Worker role.
const protocolModel = "claude-sonnet-4-6"

// The CLI gets a short-lived, per-attempt loopback credential. Its request
// must match the authorized input. Never forward CLI metadata, tools, headers
// or arbitrary system prompts to the configured Aegiss model.
func (s *session) serveModel(ctx context.Context, key string, w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.URL.Path != "/v1/messages" || r.Header.Get("X-Api-Key") != key {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Messages []llm.Message     `json:"messages"`
		Tools    []json.RawMessage `json:"tools"`
		Stream   bool              `json:"stream"`
		Max      int               `json:"max_tokens"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil || json.Unmarshal(raw, &in) != nil || len(in.Tools) != 0 || len(in.Messages) != 1 || len(in.Messages[0].Content) != 1 || in.Messages[0].Role != "user" || !in.Stream || in.Max < 1 || in.Max > MaxOutput {
		http.Error(w, "unsupported comparison request", 400)
		return
	}
	msg, _, u, err := s.Complete(ctx, llm.CompletionRequest{Messages: in.Messages})
	if err != nil {
		http.Error(w, "comparison request rejected", 400)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	type obj = map[string]any
	send := func(name string, v obj) {
		v["type"] = name
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
	}
	send("message_start", obj{"message": obj{"id": "msg_comparison", "role": "assistant", "type": "message", "model": protocolModel, "content": []any{}, "usage": obj{"input_tokens": u.InputTokens, "output_tokens": 0}}})
	send("content_block_start", obj{"index": 0, "content_block": obj{"type": "text", "text": ""}})
	send("content_block_delta", obj{"index": 0, "delta": obj{"type": "text_delta", "text": msg.Text()}})
	send("content_block_stop", obj{"index": 0})
	send("message_delta", obj{"delta": obj{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": obj{"output_tokens": u.OutputTokens}})
	send("message_stop", obj{})
}

type limitedOutput struct{ buf bytes.Buffer }

func (o *limitedOutput) Write(b []byte) (int, error) {
	if o.buf.Len()+len(b) > 128<<10 {
		return 0, errors.New("CLI output limit")
	}
	return o.buf.Write(b)
}
func (s *session) claude(ctx context.Context, bin, root string) (string, error) {
	if !filepath.IsAbs(bin) {
		return "", errors.New("Claude Code executable not configured")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	var nonce [32]byte
	rand.Read(nonce[:])
	key := hex.EncodeToString(nonce[:])
	turn, cancel := context.WithCancel(ctx)
	srv := &http.Server{ReadTimeout: 5 * time.Second, ReadHeaderTimeout: 3 * time.Second, MaxHeaderBytes: 16384, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.serveModel(turn, key, w, r) })}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ln) }()
	cmd := exec.CommandContext(ctx, bin, "-p", "--bare", "--restricted", "--strict-mcp-config", "--tools", "", "--no-session-persistence", "--permission-mode", "dontAsk", "--output-format", "json", "--max-turns", "1", "--model", protocolModel, "--system-prompt", System)
	cmd.Dir = root
	cmd.Env = []string{"HOME=" + root, "TMPDIR=" + root, "PATH=/usr/bin:/bin", "ANTHROPIC_API_KEY=" + key, "ANTHROPIC_BASE_URL=http://" + ln.Addr().String(), "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_SIMPLE=1", "CLAUDE_CODE_MAX_OUTPUT_TOKENS=" + strconv.Itoa(MaxOutput)}
	cmd.Stdin = bytes.NewBufferString(s.prompt)
	var output limitedOutput
	cmd.Stdout = &output
	cmd.WaitDelay = time.Second
	workerproc.Isolate(cmd)
	err = cmd.Run()
	cancel()
	_ = srv.Shutdown(context.Background())
	<-done
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", errors.New("Claude Code comparison failed")
	}
	var envelope struct {
		Result  string            `json:"result"`
		IsError bool              `json:"is_error"`
		Stop    string            `json:"stop_reason"`
		Denials []json.RawMessage `json:"permission_denials"`
	}
	if !s.started.Load() || json.Unmarshal(output.buf.Bytes(), &envelope) != nil || envelope.IsError || envelope.Stop != "end_turn" || len(envelope.Denials) > 0 || envelope.Result == "" {
		return "", errors.New("Claude Code returned no acceptable completion")
	}
	return envelope.Result, nil
}
