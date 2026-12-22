package runtimeapi

import (
	"errors"
	"net/http"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestControlProblemResearchPeriod(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode string
	}{
		{"terminal", db.ErrPeriodTerminal, "research_period_terminal"},
		{"expired", db.ErrPeriodExpired, "research_period_expired"},
		{"source_unavailable", db.ErrPeriodSourceUnavailable, "research_period_source_unavailable"},
		{"worker_limit", db.ErrPeriodWorkerLimit, "research_period_worker_limit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !errors.Is(tc.err, db.ErrAegissStale) {
				t.Fatalf("%v should unwrap to ErrAegissStale", tc.err)
			}
			status, body := controlProblem(tc.err)
			if status != http.StatusConflict {
				t.Fatalf("status = %d, want %d", status, http.StatusConflict)
			}
			if body["code"] != tc.wantCode {
				t.Fatalf("code = %v, want %s", body["code"], tc.wantCode)
			}
			if msg, _ := body["message"].(string); msg == "" {
				t.Fatal("expected non-empty message")
			}
		})
	}
}
