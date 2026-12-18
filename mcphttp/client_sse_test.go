package mcphttp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
)

func TestLegacySSEClientDiscoverAndCall(t *testing.T) {
	var mu sync.Mutex
	var stream http.ResponseWriter
	var flusher http.Flusher
	sessions := make(map[string]bool)
	messages := make(chan []byte, 8)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sse":
			id := "test-session"
			mu.Lock()
			sessions[id] = true
			stream, flusher = w, w.(http.Flusher)
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			fmt.Fprintf(w, "event: endpoint\ndata: %s/message?sessionId=%s\n\n", "http://"+r.Host, id)
			flusher.Flush()
			for {
				select {
				case payload := <-messages:
					fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload)
					flusher.Flush()
				case <-r.Context().Done():
					return
				}
			}
		case "/message":
			mu.Lock()
			knownSession := sessions["test-session"]
			mu.Unlock()
			if r.URL.Query().Get("sessionId") != "test-session" || !knownSession {
				http.Error(w, "unknown session", http.StatusBadRequest)
				return
			}
			var req rpcRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			if req.ID == 0 {
				return
			}
			var result any
			switch req.Method {
			case "initialize":
				result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "test", "version": "1"}}
			case "tools/list":
				result = map[string]any{"tools": []any{map[string]any{"name": "echo", "description": "echo input", "inputSchema": map[string]any{"type": "object"}}}}
			case "tools/call":
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok"}}}
			default:
				result = map[string]any{}
			}
			resultJSON, err := json.Marshal(result)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			payload, _ := json.Marshal(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: json.RawMessage(resultJSON)})
			mu.Lock()
			streamReady := stream != nil
			mu.Unlock()
			if streamReady {
				messages <- payload
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := NewSSE(ctx, "test", srv.URL+"/sse", map[string]string{"Authorization ": "Bearer test"}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	tools, err := c.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 || !strings.Contains(tools[0].Name(), "echo") {
		t.Fatalf("unexpected tools: %#v", tools)
	}
	got, err := c.Call(ctx, "echo", map[string]any{"value": "x"})
	if err != nil || got != "ok" {
		t.Fatalf("Call() = %q, %v", got, err)
	}
}

func TestMCPOriginBoundaries(t *testing.T) {
	const base = "https://example.org/sse"
	for _, dest := range []string{"https://other.example.org/post", "//other.example.org/post", "http://example.org/post", "https://example.org:444/post"} {
		if _, err := readSSEEndpoint(bufio.NewReader(strings.NewReader("data: "+dest+"\n")), base); err == nil {
			t.Errorf("accepted endpoint %q", dest)
		}
		first, _ := http.NewRequest("GET", base, nil)
		next, _ := http.NewRequest("GET", dest, nil)
		if mcpRedirect(next, []*http.Request{first}) == nil {
			t.Errorf("accepted redirect %q", dest)
		}
	}
	if got, err := readSSEEndpoint(bufio.NewReader(strings.NewReader("data: /post\n")), base); err != nil || got != "https://example.org/post" {
		t.Fatal("relative endpoint")
	}
}

func TestRemoteMCPUsesGlobalProxyAndBypassesLoopback(t *testing.T) {
	t.Cleanup(egressproxy.ResetGlobal)

	var proxyCalls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`)
	}))
	defer proxy.Close()

	egressproxy.SetGlobal(egressproxy.Config{ProxyURL: proxy.URL})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := New(ctx, "remote", "http://93.184.216.34/mcp", nil, false)
	if err != nil {
		t.Fatalf("New via global proxy failed: %v", err)
	}
	_ = c.Close()
	if proxyCalls.Load() < 1 {
		t.Fatalf("expected remote MCP HTTP client to route through global proxy")
	}

	// Loopback MCP server must bypass global proxy.
	var directCalls atomic.Int32
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`)
	}))
	defer localSrv.Close()

	before := proxyCalls.Load()
	cLocal, err := New(ctx, "local", localSrv.URL, nil, false)
	if err != nil {
		t.Fatalf("New loopback failed: %v", err)
	}
	_ = cLocal.Close()
	if directCalls.Load() < 1 || proxyCalls.Load() != before {
		t.Fatalf("expected loopback MCP server to bypass global proxy (direct=%d, proxyDelta=%d)", directCalls.Load(), proxyCalls.Load()-before)
	}
}
