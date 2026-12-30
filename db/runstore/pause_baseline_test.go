package runstore

import (
	"encoding/csv"
	"fmt"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

// Compare an identical batch across builds. The synthetic tools have no
// network, credentials, filesystem access or model dependencies.
func TestPauseBaselineLocalBatch(t *testing.T) {
	ctx, s, seed := p0Task(t)
	records, err := csv.NewReader(strings.NewReader("A\nB\nA\n")).ReadAll()
	requireP0(t, err)
	seen := map[string]bool{}
	var rows []string
	for _, r := range records {
		if !seen[r[0]] {
			rows = append(rows, r[0])
			seen[r[0]] = true
		}
	}
	inputs := []struct {
		name, output, want, state, cause string
		protect                          bool
	}{
		{"words", fmt.Sprint(len(strings.Fields("a short document"))), "3", "ok", "", false},
		{"deduplicate", strings.Join(rows, ","), "A,B", "ok", "", false},
		{"write_before_settlement", "report", "report", "ok", "worker_timeout", false},
		{"known_failure", "", "", "failed", "", false},
		{"missing_final_result", "", "", "pending", "worker_timeout", true},
		{"interrupted_report", "", "", "unknown", "planner_kill", true},
	}
	var pauses, wrong, missed, unknown, done int
	for _, tc := range inputs {
		if tc.output != tc.want {
			t.Fatal(tc.name)
		}
		e, err := s.CreateExploration(ctx, seed.ProjectID, nil, "", tc.name, 1, 0)
		requireP0(t, err)
		g := s.ExplorationGraph(e.ID)
		_, n := p0Claim(t, ctx, g)
		c := WithExecution(ctx, e.Revision, n.AttemptID)
		receiptTool := "Write"
		if tc.name == "missing_final_result" {
			receiptTool = "kalshi_trade"
		}
		id, err := g.BeginReceipt(c, n.ID, receiptTool)
		requireP0(t, err)
		result := toolreceipt.Result{Target: "fixture.txt"}
		if tc.state == "ok" {
			result.Data([]byte(tc.output))
		}
		if tc.state != "pending" {
			requireP0(t, g.FinishReceipt(c, id, tc.state, result))
		}
		state := "stopped"
		if tc.state == "ok" && tc.cause == "" {
			state = "done"
		}
		requireP0(t, g.SetIntentStateWithCause(c, n.ID, []string{"running"}, state, "", tc.cause))
		current, err := s.GetExploration(ctx, e.ID)
		requireP0(t, err)
		if current.Status == "paused" {
			pauses++
			if !tc.protect {
				wrong++
			}
		} else if tc.protect {
			missed++
		}
		rs, err := g.Receipts(ctx, 0)
		requireP0(t, err)
		if len(rs) != 1 {
			t.Fatal(rs)
		}
		if rs[0].State == "unknown" {
			unknown++
		}
		if state == "done" && current.Status == "open" && rs[0].State == "ok" && rs[0].Digest == result.Digest {
			done++
		}
	}
	t.Logf("attempts=%d successful_fixture_workers=%d pauses=%d false_pauses=%d missed=%d unknown=%d", len(inputs), done, pauses, wrong, missed, unknown)
	if wrong != 0 || missed != 0 || unknown != 2 || done != 2 {
		t.Fail()
	}
}
