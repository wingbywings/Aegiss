package agentrt

import (
	"strings"
	"testing"
)

func TestToolResultSummaryKeepsShortErrorDetail(t *testing.T) {
	got := toolResultSummary("research_submit rejected: json: unknown field \"gaps\"\nUse integer receipt_ids.\nthird\nfourth hidden", true)
	if !strings.Contains(got, "unknown field \"gaps\"") || !strings.Contains(got, "Use integer receipt_ids.") || strings.Contains(got, "fourth hidden") {
		t.Fatal(got)
	}
	if toolResultSummary("Created report.md\nfull body", false) != "Created report.md" {
		t.Fatal(toolResultSummary("Created report.md\nfull body", false))
	}
}
