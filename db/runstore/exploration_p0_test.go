package runstore

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func p0Task(t *testing.T) (context.Context, *AegissStore, *Exploration) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	t.Cleanup(func() { s.Close() })
	requireP0(t, s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "probe", "probe")
	requireP0(t, err)
	e, err := s.CreateExploration(ctx, p.ID, nil, "", "January", 1, 0)
	requireP0(t, err)
	return ctx, s, e
}
func requireP0(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func p0Claim(t *testing.T, ctx context.Context, g *ExplorationStore) (int64, *ExplorationNode) {
	goal, err := g.AddNode(ctx, "goal", map[string]any{"summary": "January"}, 0, "open", "planner")
	requireP0(t, err)
	_, err = g.AddNode(ctx, "intent", map[string]any{"summary": "write January"}, 0, "open", "planner")
	requireP0(t, err)
	n, err := g.ClaimNextIntent(ctx, "work#1")
	requireP0(t, err)
	if n == nil {
		t.Fatal("missing claim")
	}
	return goal, n
}
func TestP0ReplaceGoal(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	goal, n := p0Claim(t, ctx, g)
	ctx = WithExecution(ctx, n.Revision, n.AttemptID)
	f, err := g.RecordWorkerFact(ctx, n.ID, "work#1", map[string]any{"evidence": "Jan output"})
	requireP0(t, err)
	requireP0(t, g.SetIntentState(ctx, n.ID, []string{"running"}, "done", "ok"))
	requireP0(t, g.ProveGoal(ctx, goal, []int64{f}, "January delivered"))
	requireP0(t, s.SetExplorationStatus(ctx, e.ID, "achieved", "Jan delivered"))
	_, err = s.RestartExploration(ctx, e.ID)
	requireP0(t, err)
	next := "February inventory"
	_, err = s.UpdateExplorationDetails(ctx, e.ID, &next, nil)
	requireP0(t, err)
	if s.SetExplorationStatus(t.Context(), e.ID, "achieved", "old evidence only") == nil {
		t.Fatal("accepted stale proof after replacement")
	}
}
func TestP0Retry(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	goal, n := p0Claim(t, ctx, g)
	ctx = WithExecution(ctx, n.Revision, n.AttemptID)
	f, err := g.RecordWorkerFact(ctx, n.ID, "work#1", map[string]any{"evidence": "Jan output"})
	requireP0(t, err)
	requireP0(t, g.SetIntentState(ctx, n.ID, []string{"running"}, "blocked", "need data"))
	requireP0(t, g.SetIntentState(ctx, n.ID, []string{"blocked"}, "open", ""))
	next, err := g.ClaimNextIntent(ctx, "work#1")
	requireP0(t, err)
	if _, err := g.RecordWorkerFact(ctx, n.ID, "work#1", map[string]any{"evidence": "late"}); err == nil {
		t.Fatal("late fact")
	}
	if g.SetIntentState(ctx, n.ID, []string{"running"}, "done", "late") == nil {
		t.Fatal("late settlement")
	}
	ctx = WithExecution(ctx, next.Revision, next.AttemptID)
	requireP0(t, g.SetIntentState(ctx, n.ID, []string{"running"}, "done", "ok"))
	if g.ProveGoal(ctx, goal, []int64{f}, "January delivered") == nil {
		t.Fatal("accepted observation from blocked attempt")
	}
}
func TestP0Recovery(t *testing.T) {
	ctx, s, e := p0Task(t)
	_, err := s.pool.ExecContext(ctx, `INSERT INTO public.explorations(project_id,goal,status) SELECT $1,'later','cancelled' FROM generate_series(1,200)`, e.ProjectID)
	requireP0(t, err)
	all, err := s.OpenExplorationsAfter(ctx, 0)
	requireP0(t, err)
	for _, x := range all {
		if x.ID == e.ID {
			return
		}
	}
	t.Fatal("lost older open task")
}

func TestP0AtomicRevision(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	_, n := p0Claim(t, ctx, g)
	next := "February"
	edit := ExplorationEdit{Expected: e.Revision, Goal: &next, Constraints: []ConstraintEdit{{Mode: "invalid", Rule: "test"}}}
	if _, err := s.ReviseExploration(ctx, e.ID, edit); err == nil {
		t.Fatal("invalid constraint")
	}
	original, err := s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if original.Goal != e.Goal || original.Revision != e.Revision || original.Running != 1 {
		t.Fatal("partial edit")
	}
	edit.Constraints = nil
	edit.Goals = []string{"new goal"}
	res, err := s.ReviseExploration(ctx, e.ID, edit)
	requireP0(t, err)
	if res.Task.Revision != 2 || res.Task.Goals != 1 || res.Task.Running != 0 {
		t.Fatal(res.Task)
	}
	if _, err = s.ReviseExploration(ctx, e.ID, edit); err != ErrAegissStale {
		t.Fatal("concurrent edit accepted", err)
	}
	if _, err = g.AddNode(WithExecution(ctx, e.Revision, 0), "intent", map[string]any{}, 0, "open", "planner"); err == nil {
		t.Fatal("stale planner")
	}
	if _, err = g.RecordWorkerFact(WithExecution(ctx, e.Revision, n.AttemptID), n.ID, n.Owner, map[string]any{"evidence": "old"}); err == nil {
		t.Fatal("stale worker")
	}
	history, err := g.RevisionHistory(ctx, 0)
	requireP0(t, err)
	if len(history) != 1 {
		t.Fatal("missing revision")
	}
}
func TestP0ReceiptRecovery(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	_, n := p0Claim(t, ctx, g)
	ctx = WithExecution(ctx, n.Revision, n.AttemptID)
	id, err := g.BeginReceipt(ctx, n.ID, "Bash")
	requireP0(t, err)
	if _, err = g.RecordWorkerFact(ctx, n.ID, n.Owner, map[string]any{"evidence": "pending", "receipt_ids": []int64{id}}); err == nil {
		t.Fatal("pending receipt accepted")
	}
	_, err = g.ResetRunningIntents(ctx)
	requireP0(t, err)
	cur, err := s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if cur.Status != "paused" {
		t.Fatal("unsafe retry", cur)
	}
}

func recordBashCommand(t *testing.T, g *ExplorationStore, n *ExplorationNode, command string) {
	t.Helper()
	id := n.ID
	requireP0(t, g.AppendActivity(context.Background(), &Activity{
		NodeID: &id, AttemptID: n.AttemptID, Worker: n.Owner, Kind: "tool_use", Tool: "Bash",
		Summary: "Bash " + command, Detail: `{"command":` + jsonString(command) + `}`,
	}))
}

func jsonString(value string) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestP0InspectableBashRecovery(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	_, n := p0Claim(t, ctx, g)
	command := `grep ALL_DONE /workspace/i1/work/fetch.log`
	recordBashCommand(t, g, n, command)
	ctx = WithExecution(ctx, n.Revision, n.AttemptID)
	_, err := g.BeginBashReceipt(ctx, n.ID, command)
	requireP0(t, err)
	_, err = g.ResetRunningIntents(ctx)
	requireP0(t, err)
	cur, err := s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if cur.Status != "open" {
		t.Fatal("read-only interrupt paused", cur)
	}
	nodes, err := g.ListNodes(ctx)
	requireP0(t, err)
	found := false
	for _, node := range nodes {
		if node.ID == n.ID {
			found = true
			if node.State != "open" {
				t.Fatal("intent not reopened", node)
			}
		}
	}
	if !found {
		t.Fatal("missing intent")
	}
}

func TestP0InspectableBashSettle(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	_, n := p0Claim(t, ctx, g)
	command := `python3 -c "import json; print(json.load(open('/workspace/i1/index.json')))"`
	recordBashCommand(t, g, n, command)
	ctx = WithExecution(ctx, n.Revision, n.AttemptID)
	id, err := g.BeginBashReceipt(ctx, n.ID, command)
	requireP0(t, err)
	requireP0(t, g.FinishReceipt(ctx, id, "unknown", toolreceipt.Result{}))
	requireP0(t, g.SetIntentState(ctx, n.ID, []string{"running"}, "exhausted", "timeout"))
	cur, err := s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if cur.Status != "open" {
		t.Fatal("inspectable settle paused", cur)
	}
	nodes, err := g.ListNodes(ctx)
	requireP0(t, err)
	for _, node := range nodes {
		if node.ID == n.ID && node.State != "exhausted" {
			t.Fatal("intent state", node)
		}
	}
}

func TestP0WriteReceiptStillPauses(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	_, n := p0Claim(t, ctx, g)
	ctx = WithExecution(ctx, n.Revision, n.AttemptID)
	id, err := g.BeginReceipt(ctx, n.ID, "Write")
	requireP0(t, err)
	requireP0(t, g.FinishReceipt(ctx, id, "unknown", toolreceipt.Result{Target: "out.txt"}))
	requireP0(t, g.SetIntentState(ctx, n.ID, []string{"running"}, "exhausted", "timeout"))
	cur, err := s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if cur.Status != "paused" {
		t.Fatal("write interrupt continued", cur)
	}
}

func TestWorkerTimeoutTieredRecovery(t *testing.T) {
	// 1. Local Write + non-read-only Bash on worker_timeout stay open with kind='inspect'.
	t.Setenv("AEGISS_STRICT_TIMEOUT_PAUSE", "")
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	_, n1 := p0Claim(t, ctx, g)
	c1 := WithExecution(ctx, n1.Revision, n1.AttemptID)
	wID, err := g.BeginReceipt(c1, n1.ID, "Write")
	requireP0(t, err)
	requireP0(t, g.FinishReceipt(c1, wID, "unknown", toolreceipt.Result{Target: "out.txt"}))
	requireP0(t, g.SetIntentStateWithCause(c1, n1.ID, []string{"running"}, "exhausted", "timeout", "worker_timeout"))

	cur, err := s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if cur.Status != "open" {
		t.Fatalf("local Write timeout paused task: %+v", cur)
	}
	var kind string
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT kind FROM public.exploration_interrupts WHERE exploration_id=$1 AND event_id=$2`, e.ID, wID).Scan(&kind))
	if kind != "inspect" {
		t.Fatalf("Write timeout interrupt kind = %q, want inspect", kind)
	}

	_, n2 := p0Claim(t, ctx, g)
	cmd := "python3 scan.py > out.txt"
	recordBashCommand(t, g, n2, cmd)
	c2 := WithExecution(ctx, n2.Revision, n2.AttemptID)
	bID, err := g.BeginBashReceipt(c2, n2.ID, cmd)
	requireP0(t, err)
	requireP0(t, g.FinishReceipt(c2, bID, "unknown", toolreceipt.Result{Target: toolreceipt.Hash([]byte(cmd))}))
	requireP0(t, g.SetIntentStateWithCause(c2, n2.ID, []string{"running"}, "exhausted", "timeout", "worker_timeout"))

	cur, err = s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if cur.Status != "open" {
		t.Fatalf("local Bash timeout paused task: %+v", cur)
	}
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT kind FROM public.exploration_interrupts WHERE exploration_id=$1 AND event_id=$2`, e.ID, bID).Scan(&kind))
	if kind != "inspect" {
		t.Fatalf("Bash timeout interrupt kind = %q, want inspect", kind)
	}

	// 2. High-risk external write tools pause even on worker_timeout.
	for _, tool := range []string{"kalshi_trade", "mcp:1:place_order"} {
		ctx2, s2, e2 := p0Task(t)
		g2 := s2.ExplorationGraph(e2.ID)
		_, n := p0Claim(t, ctx2, g2)
		c := WithExecution(ctx2, n.Revision, n.AttemptID)
		rid, err := g2.BeginReceipt(c, n.ID, tool)
		requireP0(t, err)
		requireP0(t, g2.FinishReceipt(c, rid, "unknown", toolreceipt.Result{}))
		requireP0(t, g2.SetIntentStateWithCause(c, n.ID, []string{"running"}, "exhausted", "timeout", "worker_timeout"))
		got, err := s2.GetExploration(ctx2, e2.ID)
		requireP0(t, err)
		if got.Status != "paused" {
			t.Fatalf("tool %s timeout did not pause task: %+v", tool, got)
		}
		var k string
		requireP0(t, s2.pool.QueryRowContext(ctx2, `SELECT kind FROM public.exploration_interrupts WHERE exploration_id=$1 AND event_id=$2`, e2.ID, rid).Scan(&k))
		if k != "pause" {
			t.Fatalf("tool %s timeout interrupt kind = %q, want pause", tool, k)
		}
	}

	// 3. Strict mode pauses local Write on worker_timeout as well.
	t.Setenv("AEGISS_STRICT_TIMEOUT_PAUSE", "1")
	ctx3, s3, e3 := p0Task(t)
	g3 := s3.ExplorationGraph(e3.ID)
	_, n3 := p0Claim(t, ctx3, g3)
	c3 := WithExecution(ctx3, n3.Revision, n3.AttemptID)
	rid3, err := g3.BeginReceipt(c3, n3.ID, "Write")
	requireP0(t, err)
	requireP0(t, g3.FinishReceipt(c3, rid3, "unknown", toolreceipt.Result{Target: "strict.txt"}))
	requireP0(t, g3.SetIntentStateWithCause(c3, n3.ID, []string{"running"}, "exhausted", "timeout", "worker_timeout"))
	got3, err := s3.GetExploration(ctx3, e3.ID)
	requireP0(t, err)
	if got3.Status != "paused" {
		t.Fatalf("strict mode Write timeout did not pause task: %+v", got3)
	}
}
func TestP0RecoveryPages(t *testing.T) {
	ctx, s, e := p0Task(t)
	p, err := s.CreateProject(ctx, "second", "second")
	requireP0(t, err)
	_, err = s.pool.ExecContext(ctx, `INSERT INTO public.explorations(project_id,goal,status) SELECT $1,'later','open' FROM generate_series(1,199)`, p.ID)
	requireP0(t, err)
	_, err = s.CreateExplorationWithFiles(ctx, p.ID, nil, "", "paused", 1, 0, true, nil)
	requireP0(t, err)
	var after int64
	count := 0
	for {
		page, err := s.OpenExplorationsAfter(ctx, after)
		requireP0(t, err)
		if len(page) == 0 {
			break
		}
		for _, x := range page {
			if x.ID <= after || x.Status != "open" {
				t.Fatal("bad cursor")
			}
			after = x.ID
			count++
		}
	}
	if count != 200 || after <= e.ID {
		t.Fatal("missing open tasks", count)
	}
}

func TestP0ConcurrentRevision(t *testing.T) {
	ctx, s, e := p0Task(t)
	ch := make(chan error, 2)
	for _, goal := range []string{"February", "March"} {
		go func() {
			_, err := s.ReviseExploration(ctx, e.ID, ExplorationEdit{Expected: e.Revision, Goal: &goal})
			ch <- err
		}()
	}
	a, b := <-ch, <-ch
	if !((a == nil && b == ErrAegissStale) || (a == ErrAegissStale && b == nil)) {
		t.Fatal(a, b)
	}
	current, err := s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if current.Revision != 2 {
		t.Fatal(current)
	}
	g := s.ExplorationGraph(e.ID)
	_, err = g.AddNode(ctx, "goal", map[string]any{"summary": "human requirement"}, 0, "open", "user")
	requireP0(t, err)
	batch := &TaskFileBatch{Files: []TaskFile{{Path: "input.txt"}}, Install: func(int64) error { return nil }}
	_, err = g.AppendFiles(ctx, batch)
	requireP0(t, err)
	current, err = s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if current.Revision != 3 || current.Goals != 1 {
		t.Fatal(current)
	}
}

func TestP0InterruptedApproval(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	_, n := p0Claim(t, ctx, g)
	_, err := s.pool.ExecContext(ctx, `INSERT INTO public.approval_requests(project_id,exploration_id,intent_id,tool) VALUES ($1,$2,$3,'Bash')`, e.ProjectID, e.ID, n.ID)
	requireP0(t, err)
	for range 2 {
		_, err = g.ResetRunningIntents(ctx)
		requireP0(t, err)
		cur, err := s.GetExploration(ctx, e.ID)
		requireP0(t, err)
		if cur.Status != "paused" {
			t.Fatal("pending approval replayed")
		}
	}
}

func TestP0ProjectRecovery(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	defer s.Close()
	requireP0(t, s.SetInitialPassword(ctx, []byte("fixture")))
	var project, task, goal, fact int64
	data := []byte("snapshot")
	for _, label := range []string{"other", "selected"} {
		p, err := s.CreateProject(ctx, label, label)
		requireP0(t, err)
		e, err := s.CreateExploration(ctx, p.ID, nil, "", label, 1, 0)
		requireP0(t, err)
		g := s.ExplorationGraph(e.ID)
		id, n := p0Claim(t, ctx, g)
		attempt := WithExecution(ctx, n.Revision, n.AttemptID)
		rid, err := g.BeginReceipt(attempt, n.ID, "Write")
		requireP0(t, err)
		result := toolreceipt.Result{Target: "out.txt"}
		result.Data(data)
		requireP0(t, g.FinishReceipt(attempt, rid, "ok", result))
		f, err := g.RecordWorkerFact(attempt, n.ID, n.Owner, map[string]any{"evidence": "snapshot", "receipt_ids": []int64{rid}})
		requireP0(t, err)
		requireP0(t, g.SetIntentState(attempt, n.ID, []string{"running"}, "done", "ok"))
		_, err = s.pool.ExecContext(ctx, `INSERT INTO public.exploration_deliveries(exploration_id,revision,goal_id,fact_id,name,digest,content) VALUES ($1,1,$2,$3,'out.txt',$4,$5)`, e.ID, id, f, result.Digest, data)
		requireP0(t, err)
		_, err = g.RecordProofGap(ctx, id, "test", ProofGap{Code: "test", Message: "evidence"})
		requireP0(t, err)
		next := "replacement"
		_, err = s.ReviseExploration(ctx, e.ID, ExplorationEdit{Goal: &next})
		requireP0(t, err)
		project, task, goal, fact = p.ID, e.ID, id, f
	}
	_, target, _ := newAegissTestDatabase(t)
	err = ReadRecovery(ctx, dsn, project, func(c RecoveryCatalog, read func(string, func([]byte) error) error) error {
		return RestoreRecovery(ctx, target, c, "fixture", func(load func(string, []json.RawMessage) error) error {
			for _, table := range c.Tables {
				count := 0
				if err := read(table, func(row []byte) error { count++; return load(table, []json.RawMessage{row}) }); err != nil {
					return err
				}
				switch table {
				case "exploration_proof_gaps", "exploration_deliveries", "exploration_attempts", "exploration_revisions", "execution_receipts":
					if count != 1 {
						t.Fatalf("project isolation %s=%d", table, count)
					}
				}
			}
			return nil
		}, func(BackupInventory) error { return nil })
	})
	requireP0(t, err)
	pool, err := aegissPool(target)
	requireP0(t, err)
	defer pool.Close()
	var valid bool
	requireP0(t, pool.QueryRowContext(ctx, `SELECT count(*)=1 FROM public.exploration_proof_gaps WHERE exploration_id=$1 AND revision=1 AND goal_id=$2`, task, goal).Scan(&valid))
	if !valid {
		t.Fatal("proof gaps lost on restore")
	}
	requireP0(t, pool.QueryRowContext(ctx, `SELECT content=$1 AND digest=encode(sha256(content),'hex') FROM public.exploration_deliveries WHERE exploration_id=$2 AND goal_id=$3 AND fact_id=$4`, data, task, goal, fact).Scan(&valid))
	if !valid {
		t.Fatal("snapshot corrupted")
	}
}

func TestP0RevisionSettlementRace(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	goal, n := p0Claim(t, ctx, g)
	attempt := WithExecution(ctx, n.Revision, n.AttemptID)
	f, err := g.RecordWorkerFact(attempt, n.ID, n.Owner, map[string]any{"evidence": "January"})
	requireP0(t, err)
	requireP0(t, g.SetIntentState(attempt, n.ID, []string{"running"}, "done", ""))
	requireP0(t, g.ProveGoal(attempt, goal, []int64{f}, "January"))
	finish := make(chan error, 1)
	go func() { finish <- s.SetExplorationStatus(attempt, e.ID, "achieved", "January") }()
	next := "February"
	_, err = s.ReviseExploration(ctx, e.ID, ExplorationEdit{Expected: e.Revision, Goal: &next, Restart: true})
	requireP0(t, err)
	if err = <-finish; err != nil && err != ErrAegissStale {
		t.Fatal(err)
	}
	cur, err := s.GetExploration(ctx, e.ID)
	requireP0(t, err)
	if cur.Status != "open" || cur.Met != 0 || cur.Revision != 2 || cur.Goal != next {
		t.Fatal(cur)
	}
}

func TestP0DeliveryListMetadata(t *testing.T) {
	ctx, s, e := p0Task(t)
	g := s.ExplorationGraph(e.ID)
	goal1, n1 := p0Claim(t, ctx, g)
	attempt1 := WithExecution(ctx, n1.Revision, n1.AttemptID)
	f1, err := g.RecordWorkerFact(attempt1, n1.ID, n1.Owner, map[string]any{"evidence": "r1"})
	requireP0(t, err)
	requireP0(t, g.SetIntentState(attempt1, n1.ID, []string{"running"}, "done", "ok"))
	_, err = s.pool.ExecContext(ctx, `INSERT INTO public.exploration_deliveries(exploration_id,revision,goal_id,fact_id,name,digest,content,created_at) VALUES ($1,1,$2,$3,'report-v1.md',$4,$5,now() - interval '1 hour')`, e.ID, goal1, f1, toolreceipt.Hash([]byte("v1")), []byte("v1"))
	requireP0(t, err)

	next := "Deliver final report"
	_, err = s.ReviseExploration(ctx, e.ID, ExplorationEdit{Expected: e.Revision, Goal: &next, Restart: true})
	requireP0(t, err)
	goal2, err := g.AddNode(ctx, NodeKindGoal, map[string]any{"summary": next}, 0, StateGoalOpen, "test")
	requireP0(t, err)
	_, err = g.AddNode(ctx, "intent", map[string]any{"summary": next}, 0, "open", "planner")
	requireP0(t, err)
	n2, err := g.ClaimNextIntent(ctx, "work#2")
	requireP0(t, err)
	if n2 == nil || n2.Revision != 2 {
		t.Fatalf("missing second revision claim: %+v", n2)
	}
	attempt2 := WithExecution(ctx, n2.Revision, n2.AttemptID)
	f2, err := g.RecordWorkerFact(attempt2, n2.ID, n2.Owner, map[string]any{"evidence": "r2"})
	requireP0(t, err)
	err = g.SetIntentState(attempt2, n2.ID, []string{"running"}, "done", "ok")
	requireP0(t, err)
	_, err = s.pool.ExecContext(ctx, `INSERT INTO public.exploration_deliveries(exploration_id,revision,goal_id,fact_id,name,digest,content,created_at) VALUES ($1,2,$2,$3,'report-v2.md',$4,$5,now())`, e.ID, goal2, f2, toolreceipt.Hash([]byte("final")), []byte("final"))
	requireP0(t, err)

	items, err := g.DeliveryList(ctx)
	requireP0(t, err)
	if len(items) != 2 {
		t.Fatalf("expected 2 deliveries, got %d", len(items))
	}
	var first, second struct {
		Revision    int64  `json:"revision"`
		GoalID      int64  `json:"goal_id"`
		GoalSummary string `json:"goal_summary"`
		Name        string `json:"name"`
		SizeBytes   int64  `json:"size_bytes"`
		CreatedAt   string `json:"created_at"`
	}
	requireP0(t, json.Unmarshal(items[0], &first))
	requireP0(t, json.Unmarshal(items[1], &second))
	if first.Revision != 2 || second.Revision != 1 {
		t.Fatalf("expected revision DESC order, got %d then %d", first.Revision, second.Revision)
	}
	if first.GoalSummary != "Deliver final report" || first.SizeBytes != 5 || first.CreatedAt == "" {
		t.Fatalf("unexpected first delivery metadata: %+v", first)
	}
	if second.Name != "report-v1.md" || second.SizeBytes != 2 || second.CreatedAt == "" {
		t.Fatalf("unexpected second delivery metadata: %+v", second)
	}
}
