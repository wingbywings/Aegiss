package runstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func TestPauseIncidentAggregationAndReview(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	start := func() (*ExplorationNode, int64) {
		_, n := p0Claim(t, ctx, g)
		id, err := g.BeginReceipt(WithExecution(ctx, n.Revision, n.AttemptID), n.ID, "Write")
		requireP0(t, err)
		return n, id
	}
	settle := func(n *ExplorationNode, cause string) {
		requireP0(t, g.SetIntentStateWithCause(WithExecution(ctx, n.Revision, n.AttemptID), n.ID, []string{"running"}, "stopped", "", cause))
	}
	render := func(items []ClassifiedUncertainReceipt, _ []int64) Activity {
		return Activity{Kind: "result", Worker: "planner", Tool: "uncertain-operation-pause", IsError: true, Detail: fmt.Sprintf("%s #%d (%d)", items[0].Cause, items[0].ID, len(items))}
	}
	// The oldest receipt can be the last one interrupted.
	peer, peerID := start()
	root, rootID := start()
	settle(root, "planner_kill")
	first, err := g.AppendInterruptNotice(ctx, e.Revision, 0, false, render)
	requireP0(t, err)
	if first == nil || first.NoticeVersion != 1 {
		t.Fatal(first)
	}
	requireP0(t, g.ReviewInterrupt(ctx, e.Revision, rootID, true))
	if err = g.ReviewInterrupt(ctx, e.Revision, rootID, false); !errors.Is(err, ErrAegissStale) {
		t.Fatal("second decision", err)
	}
	exp, err := s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if exp.Status != "paused" {
		t.Fatal("review resumed task")
	}
	settle(peer, "cascade_pause")
	pending, err := s.PendingInterruptTasks(ctx)
	requireP0(t, err)
	if len(pending) != 1 || pending[0] != e.ID {
		t.Fatal(pending)
	}
	var wg sync.WaitGroup
	published := make(chan *Activity, 6)
	for range 6 {
		wg.Go(func() {
			a, err := s.ExplorationGraph(e.ID).AppendInterruptNotice(ctx, e.Revision, 0, false, render)
			if err != nil {
				t.Error(err)
			}
			if a != nil {
				published <- a
			}
		})
	}
	wg.Wait()
	close(published)
	if len(published) != 1 {
		t.Fatalf("published %d times", len(published))
	}
	a := <-published
	if a.ID != first.ID || a.NoticeVersion != 2 || a.Detail != fmt.Sprintf("planner_kill #%d (2)", rootID) || !a.CreatedAt.Equal(first.CreatedAt) {
		t.Fatal(a)
	}
	page, _, err := g.ActivityPage(ctx, ActivityPageFilter{Session: "planner"})
	requireP0(t, err)
	if len(page) != 1 || page[0].NoticeVersion != 2 || page[0].Detail != a.Detail {
		t.Fatal(page)
	}
	requireP0(t, s.SetExplorationStatus(ctx, e.ID, "open", ""))
	receipts, err := g.PauseReceipts(ctx, 0)
	requireP0(t, err)
	if len(receipts) != 2 {
		t.Fatal(receipts)
	}
	for _, r := range receipts {
		var audit struct {
			ActivityID int64      `json:"activity_id"`
			Resumed    *time.Time `json:"resumed_at"`
			Reviewed   *time.Time `json:"resolved_at"`
			Cause      string     `json:"cause"`
			Resolution string     `json:"resolution"`
		}
		requireP0(t, json.Unmarshal(r.Interrupt, &audit))
		if r.State != "unknown" || audit.ActivityID != a.ID || audit.Resumed == nil {
			t.Fatal(r, audit)
		}
		if r.ID == rootID && (audit.Reviewed == nil || audit.Resolution != "operator_observed_effect" || audit.Cause != "planner_kill") {
			t.Fatal(audit)
		}
		if r.ID == peerID && (audit.Reviewed != nil || audit.Resolution != "" || audit.Cause != "cascade_pause") {
			t.Fatal(audit)
		}
	}
	if err = g.ReviewInterrupt(ctx, e.Revision+1, peerID, false); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	requireP0(t, g.ReviewInterrupt(ctx, e.Revision, peerID, false))
	next, id := start()
	_, err = s.pool.ExecContext(ctx, `UPDATE public.execution_receipts SET tool='kalshi_trade' WHERE id=$1`, id)
	requireP0(t, err)
	settle(next, "worker_timeout")
	a, err = g.AppendInterruptNotice(ctx, e.Revision, 0, false, render)
	requireP0(t, err)
	if a == nil || a.ID == first.ID || a.Detail != fmt.Sprintf("worker_timeout #%d (1)", id) {
		t.Fatal("second pause merged with first", a)
	}
	_, err = s.ReviseExploration(ctx, e.ID, ExplorationEdit{Expected: e.Revision, Restart: true})
	requireP0(t, err)
	var closed bool
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT resumed_at IS NOT NULL AND resolved_at IS NULL FROM public.exploration_interrupts WHERE exploration_id=$1 AND event_id=$2 AND kind='pause'`, e.ID, id).Scan(&closed))
	if !closed {
		t.Fatal("restart did not close pause independently of review")
	}
}

func TestReceiptSettlementRace(t *testing.T) {
	ctx, s, e := p0Task(t)
	for _, order := range []string{"return_first", "settle_first", "concurrent"} {
		t.Run(order, func(t *testing.T) {
			task, err := s.CreateExploration(ctx, e.ProjectID, nil, "", "test", 1, 0)
			requireP0(t, err)
			g := s.ExplorationGraph(task.ID)
			_, n := p0Claim(t, ctx, g)
			c := WithExecution(ctx, n.Revision, n.AttemptID)
			rid, err := g.BeginReceipt(c, n.ID, "kalshi_trade")
			requireP0(t, err)
			result := toolreceipt.Result{Target: "example.txt"}
			result.Data([]byte("example"))
			obs := ReceiptObservation{ReturnedAt: time.Now().UTC(), Provisional: "ok"}
			finish := func() error { return g.FinishObservedReceipt(c, rid, "ok", result, &obs) }
			settle := func() error {
				return g.SetIntentStateWithCause(c, n.ID, []string{"running"}, "exhausted", "", "worker_timeout")
			}
			var finishErr, settleErr error
			switch order {
			case "return_first":
				finishErr = finish()
				settleErr = settle()
			case "settle_first":
				settleErr = settle()
				finishErr = finish()
			default:
				var wg sync.WaitGroup
				wg.Go(func() { finishErr = finish() })
				wg.Go(func() { settleErr = settle() })
				wg.Wait()
			}
			requireP0(t, settleErr)
			receipts, err := g.Receipts(ctx, 0)
			requireP0(t, err)
			if len(receipts) != 1 {
				t.Fatal(receipts)
			}
			r := receipts[0]
			var audit ReceiptObservation
			requireP0(t, json.Unmarshal(r.Observation, &audit))
			if audit.Digest != result.Digest || audit.Provisional != "ok" || !audit.ReturnedAt.Equal(obs.ReturnedAt) {
				t.Fatal(audit)
			}
			current, err := s.GetExploration(ctx, task.ID)
			requireP0(t, err)
			if finishErr == nil {
				if order == "settle_first" || r.State != "ok" || current.Status != "open" || r.Interrupt != nil {
					t.Fatal(order, r, current.Status)
				}
			} else if order == "return_first" || !errors.Is(finishErr, ErrAegissStale) || r.State != "unknown" || current.Status != "paused" || r.Interrupt == nil || r.Digest != "" {
				t.Fatal(order, r, current.Status, finishErr)
			}
			if _, err = g.BeginReceipt(c, n.ID, "Write"); err == nil {
				t.Fatal("new call after settlement")
			}
		})
	}
}

// Old operator_resumed rows closed notifications, but contained no evidence
// about the operation. Reapplying the migration must preserve real decisions.
func TestInterruptAuditLegacyResume(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	_, n := p0Claim(t, ctx, g)
	c := WithExecution(ctx, n.Revision, n.AttemptID)
	id, err := g.BeginReceipt(c, n.ID, "kalshi_trade")
	requireP0(t, err)
	requireP0(t, g.SetIntentStateWithCause(c, n.ID, []string{"running"}, "exhausted", "", "worker_timeout"))
	_, err = g.AppendInterruptNotice(ctx, e.Revision, 0, false, func(_ []ClassifiedUncertainReceipt, _ []int64) Activity {
		return Activity{Worker: "planner", Kind: "result", Tool: "uncertain-operation-pause"}
	})
	requireP0(t, err)
	when := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	_, err = s.pool.ExecContext(ctx, `UPDATE public.exploration_interrupts SET resolution='operator_resumed',resolved_at=$1 WHERE event_id=$2`, when, id)
	requireP0(t, err)
	script, err := migrations.ReadFile("migrations/000102_interrupt_audit.sql")
	requireP0(t, err)
	migrate := func() { t.Helper(); _, err := s.pool.ExecContext(ctx, string(script)); requireP0(t, err) }
	migrate()
	var resumed time.Time
	var reviewed bool
	var resolution string
	read := func() {
		t.Helper()
		requireP0(t, s.pool.QueryRowContext(ctx, `SELECT resumed_at,resolved_at IS NOT NULL,resolution FROM public.exploration_interrupts WHERE event_id=$1`, id).Scan(&resumed, &reviewed, &resolution))
	}
	read()
	if !resumed.Equal(when) || reviewed || resolution != "" {
		t.Fatal(resumed, reviewed, resolution)
	}
	requireP0(t, g.ReviewInterrupt(ctx, e.Revision, id, false))
	migrate()
	read()
	if !resumed.Equal(when) || !reviewed || resolution != "operator_observed_no_effect" {
		t.Fatal(resumed, reviewed, resolution)
	}
}
