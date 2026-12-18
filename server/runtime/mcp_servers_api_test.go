package runtimeapi

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMCPConfigurationAndRedaction(t *testing.T) {
	for _, protocol := range []string{"http", "sse"} {
		req := mcpServerPayload{Name: "docs", Transport: protocol, URL: "https://example.org/hidden?key=secret", Headers: map[string]string{"Authorization": "Bearer secret"}}
		m, problem := req.definition(nil)
		if problem != "" || m.Env["Authorization"] != "Bearer secret" {
			t.Fatal("header mapping")
		}
		edit := mcpServerPayload{KeepEndpoint: true, Transport: protocol, Name: "renamed"}
		kept, problem := edit.definition(m)
		if problem != "" || kept.URL != req.URL || kept.Env["Authorization"] != "Bearer secret" {
			t.Fatal("retention")
		}
		edit.Headers = map[string]string{}
		cleared, problem := edit.definition(m)
		if problem != "" || len(cleared.Env) != 0 {
			t.Fatal("clear credentials")
		}
		edit.URL = "https://other.example.org"
		if _, problem = edit.definition(m); problem == "" {
			t.Fatal("reused saved credentials at another URL")
		}
		redactMCP(m)
		data, err := json.Marshal(m)
		if err != nil || strings.Contains(string(data), "secret") || m.URL != "https://example.org" {
			t.Fatal("connection details exposed")
		}
	}
}
func TestMCPInvalidConfig(t *testing.T) {
	for _, item := range []mcpServerPayload{
		{Transport: "http", URL: "file:///tmp"},
		{Transport: "sse", URL: "https://user:secret@example.org"},
		{Transport: "http", URL: "https://example.org", Headers: map[string]string{"a": "1", "A": "2"}},
		{Transport: "http", URL: "https://example.org", Headers: map[string]string{"X": "a\nb"}},
		{Transport: "stdio", Command: "echo", Env: map[string]string{"a=b": "x"}},
		{Transport: "stdio", Command: "echo", Headers: map[string]string{"a": "x"}},
		{Transport: "stdio", Command: "echo", Args: []string{"\x00"}},
		{Transport: "stdio", Command: ""},
	} {
		item.Name = "sample"
		if _, problem := item.definition(nil); problem == "" {
			t.Errorf("accepted invalid %s connection", item.Transport)
		}
	}
}

func TestMCPDomainAccessEdits(t *testing.T) {
	on := true
	req := mcpServerPayload{Name: "reports", Transport: "http", URL: "https://example.invalid/mcp", SaveSnapshots: &on}
	for _, scope := range [][]int64{nil, {}, {0}, {-1}, {1, 1}} {
		req.ProjectIDs = scope
		if _, issue := req.definition(nil); issue != "invalid_mcp_scope" {
			t.Fatalf("accepted scope %v", scope)
		}
	}
	req.ProjectIDs = []int64{1, 3}
	m, issue := req.definition(nil)
	if issue != "" {
		t.Fatal(issue)
	}
	edit := mcpServerPayload{Name: m.Name, Transport: m.Transport, KeepEndpoint: true}
	kept, issue := edit.definition(m)
	if issue != "" || len(kept.ProjectIDs) != 2 || !kept.SaveSnapshots {
		t.Fatal("legacy edit lost restrictions")
	}
}
