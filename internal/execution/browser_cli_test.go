package execution

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/resource"
)

func TestBrowserDecisionBoundaries(t *testing.T) {
	role := db.AgentRole{Kind: "worker"}
	open := commandTools(role, []llm.ToolSchema{browserTool(false)})
	browse := commandTools(role, []llm.ToolSchema{browserTool(true)})
	call := func(set *ToolSet, raw string) bool {
		_, err := set.Call(t.Context(), "playwright_cli", json.RawMessage(raw))
		return err == nil
	}
	first := `{"browser":{"command":"open"}}`
	fill := `{"browser":{"command":"fill","ref":"f2e13","value":"private text"}}`
	if !call(open, first) || call(browse, first) || call(open, fill) || !call(browse, fill) {
		t.Fatal("unexpected CLI state transitions")
	}
	if summary := SummarizeTurn(fill, "", func(s string) string { return s }); summary.Kind != "playwright_cli" || len(summary.Items) != 1 || summary.Items[0] != "fill" {
		t.Fatalf("browser values must not appear in activity: %+v", summary)
	}
	d, err := decodeDecision(first)
	if err != nil || allowedDecision(d, nil) || !allowedDecision(d, open.Schemas()) {
		t.Fatal("text reply bypassed tool scope")
	}
	role.Tools = db.AgentTools{"write_text"}
	if call(commandTools(role, []llm.ToolSchema{browserTool(false)}), first) {
		t.Fatal("disabled worker used the browser")
	}
	for _, raw := range []string{
		`{"browser":{"command":"eval","value":"1"}}`,
		`{"browser":{"command":"open","url":"http://localhost/"}}`,
		`{"browser":{"command":"fill","ref":"e1","value":"--config=file"}}`,
		`{"browser":{"command":"click","ref":"#form"}}`,
		`{"browser":{"command":"click","ref":"e1","script":"anything"}}`,
		`{"browser":{"command":"press","value":"Control+L"}}`,
		`{"browser":{"command":"snapshot"},"search":"extra"}`,
		`{"browser":{"command":"snapshot"},"execute":true,"summary":"extra"}`,
		`{"browser":{"command":"snapshot"},"steps":[{"operation":"write_text"}]}`,
	} {
		if _, err := decodeDecision(raw); err == nil || call(browse, raw) {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestBrowserSessionScope(t *testing.T) {
	site, err := resource.OpenBrowserSite(1, "https://test.invalid/start", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	session := func(frame string) *cliSession {
		return &cliSession{ctx: context.Background(), site: site, in: json.NewEncoder(io.Discard), out: bufio.NewScanner(strings.NewReader(frame))}
	}
	for _, frame := range []string{`{"url":"https://test.invalid/file","kind":"download"}`, `{"result":{"url":"https://other.invalid/start"}}`} {
		if _, err := session(frame).act(browserCommand{Command: "open"}); !errors.Is(err, ErrBrowserSnapshot) {
			t.Fatal("invalid worker response accepted", err)
		}
	}
	c := session(`{"result":{"url":"https://test.invalid/start","snapshot":"ready"}}`)
	if result, err := c.act(browserCommand{Command: "open"}); err != nil || result.Snapshot != "ready" {
		t.Fatal(err)
	}
	for _, url := range []string{"file:///tmp/data", "https://other.invalid/start", "https://test.invalid/file", "https://test.invalid/start?q=test"} {
		if _, err := c.act(browserCommand{Command: "goto", URL: url}); !errors.Is(err, resource.ErrBrowserSite) {
			t.Fatal("forbidden navigation", url, err)
		}
	}
	c.actions = maxBrowserActions
	if _, err := c.act(browserCommand{Command: "snapshot"}); !errors.Is(err, resource.ErrBrowserSite) {
		t.Fatal("session exceeded budget")
	}
}

func TestTaskBrowserMode(t *testing.T) {
	e := Engine{Browser: &BrowserSource{cli: true, public: true}}
	if e.BrowserCLIMode(1) != "public" || !e.BrowserCLIReady(2) || e.BrowserCLIReady(0) {
		t.Fatal("unexpected automatic project scope")
	}
	e.Browser.ProjectID = 1
	if e.BrowserCLIReady(2) {
		t.Fatal("project override leaked")
	}
	e.BrowserSite = &resource.BrowserSite{}
	if e.BrowserCLIMode(1) != "fixed" {
		t.Fatal("fixed site not preserved")
	}
	if e.BrowserCLIReady(0) { t.Fatal("missing project") }
	if got := taskBrowserURL("打开网页", "使用浏览器访问https://www.example.org，获取十篇博文。"); got != "https://www.example.org" {
		t.Fatal(got)
	}
	if got := taskBrowserURL("https://127.0.0.1/", "https://example.org/?q=1"); got != "https://example.org/?q=1" {
		t.Fatal(got)
	}
	if got := browserNotice(&browserObservation{URL: "https://example.com/login?next=/"}); got != "login_page" {
		t.Fatal(got)
	}
	if got := browserNotice(&browserObservation{URL: "https://example.com/"}); got != "empty_snapshot" {
		t.Fatal(got)
	}
	if got := browserNoticeWithErr(&browserObservation{Failed: true}, "synthetic_dns_blocked"); got != "synthetic_dns_blocked" {
		t.Fatal(got)
	}
	if got := browserNoticeWithErr(&browserObservation{Failed: true}, ""); got != "action_failed" {
		t.Fatal(got)
	}
	if got := browserNoticeWithErr(&browserObservation{URL: "https://example.com/login"}, "http_403"); got != "login_page" {
		t.Fatal(got)
	}
	if got := browserNoticeWithErr(&browserObservation{URL: "https://example.com/"}, "http_403"); got != "empty_snapshot" {
		t.Fatal(got)
	}
	if !(browserCommand{Command: "press", Value: "PageDown"}).valid() {
		t.Fatal("scroll unavailable")
	}
	if d, err := decodeDecision(`{"browser":{"command":"open","url":"https://example.org/?q=1"}}`); err != nil || d.Browser == nil {
		t.Fatal(d, err)
	}
}
