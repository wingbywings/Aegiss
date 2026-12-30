package agentrt

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	acperm "github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/transcript"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/sidequestion"
)

type stubProvider struct {
	mu      sync.Mutex
	calls   []llm.CompletionRequest
	handler func(callIdx int, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error)
}

func (p *stubProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.mu.Lock()
	idx := len(p.calls)
	p.calls = append(p.calls, req)
	h := p.handler
	p.mu.Unlock()
	return h(idx, req)
}

func (p *stubProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		msg, stop, usage, err := p.Complete(ctx, req)
		if err != nil {
			yield(llm.StreamEvent{}, err)
			return
		}
		if !yield(llm.StreamEvent{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: usage.InputTokens}}, nil) {
			return
		}
		for _, b := range msg.Content {
			switch b.Type {
			case llm.BlockText:
				if !yield(llm.StreamEvent{Type: llm.SETextDelta, Text: b.Text}, nil) {
					return
				}
			case llm.BlockToolUse:
				if !yield(llm.StreamEvent{Type: llm.SEToolUseStart, ToolID: b.ID, ToolName: b.Name}, nil) {
					return
				}
				if !yield(llm.StreamEvent{Type: llm.SEToolInputJSON, Text: string(b.Input)}, nil) {
					return
				}
			}
		}
		if !yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: stop, Usage: llm.Usage{OutputTokens: usage.OutputTokens}}, nil) {
			return
		}
		yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
	}
}

func TestColdGraphHotColdAndDigestSignature(t *testing.T) {
	nodes := []cgNode{
		{ID: 1, Kind: db.NodeKindFact, State: db.StateFactOrigin},
		{ID: 2, Kind: db.NodeKindIntent, State: db.StateIntentDone},
		{ID: 3, Kind: db.NodeKindFact, State: db.StateFactConfirmed},
		{ID: 4, Kind: db.NodeKindIntent, State: db.StateIntentRunning},
		{ID: 5, Kind: db.NodeKindFact, State: db.StateFactConfirmed},
	}
	edges := []cgEdge{
		{From: 1, Rel: db.RelSpawns, To: 2},
		{From: 2, Rel: db.RelYields, To: 3},
		{From: 1, Rel: db.RelSpawns, To: 4},
		{From: 4, Rel: db.RelYields, To: 5},
	}
	g := newColdGraph(nodes, edges)
	hot := g.hotSet()
	if !hot[1] || !hot[4] || !hot[5] {
		t.Fatalf("expected root, live intent, and direct child fact to be hot: %+v", hot)
	}
	if hot[2] || hot[3] {
		t.Fatalf("expected settled branch 2->3 to be cold: %+v", hot)
	}

	structCold := g.structuralCold(hot)
	stamps := map[int64]*int64{}
	ops := computeStampOps(structCold, stamps, 1)
	applyStampsInPlace(stamps, ops)

	eligEarly := g.eligibleCold(structCold, stamps, 4, coldParams{R: 6, K: 2})
	if len(eligEarly) != 0 {
		t.Fatalf("expected debounce R=6 to hold cold nodes at round 4: %+v", eligEarly)
	}
	eligReady := g.eligibleCold(structCold, stamps, 7, coldParams{R: 6, K: 2})
	if !eligReady[2] || !eligReady[3] {
		t.Fatalf("expected nodes 2 and 3 eligible at round 7: %+v", eligReady)
	}
	groups := g.groupCold(eligReady, 2)
	if len(groups) != 1 || len(groups[0]) != 2 || groups[0][0] != 2 || groups[0][1] != 3 {
		t.Fatalf("unexpected cold group: %+v", groups)
	}
	sig1 := digestSignature([]int64{3, 2}, map[int64]int{2: 1, 3: 1})
	sig2 := digestSignature([]int64{2, 3}, map[int64]int{2: 1, 3: 2})
	if sig1 == sig2 {
		t.Fatal("expected content version bump to change digest signature")
	}
}

func TestCancelCauseTerminalTextAndTaskClock(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(AbortPlannerKill)
	code, label, sum, ok := AbortReason(ctx)
	if !ok || code != "planner_kill" || label != "planner_kill" || !strings.Contains(sum, "Planner") {
		t.Fatalf("unexpected AbortReason: ok=%v code=%q label=%q sum=%q", ok, code, label, sum)
	}

	tr := &runTrace{startedAt: time.Now().Add(-5 * time.Second)}
	tr.start("tu_1", "Bash", `{"command":"sleep 99"}`)
	s, d := terminalText(ctx, &harness.Terminal{Reason: harness.ReasonAbortedTools, Turns: 3}, tr)
	if !strings.Contains(s, "planner_kill") || !strings.Contains(d, "Bash") {
		t.Fatalf("unexpected terminalText: sum=%q detail=%q", s, d)
	}

	deadline := time.Now().Add(40 * time.Second).Unix()
	eff, clamped := clampMaxDuration(deadline, 5*time.Minute)
	if !clamped || eff > 45*time.Second || eff < 30*time.Second {
		t.Fatalf("unexpected clampMaxDuration: eff=%v clamped=%v", eff, clamped)
	}
}

func TestTaskRunDeadlineAndWrapup(t *testing.T) {
	if d, clamped := clampMaxDuration(0, 0); d != 0 || clamped {
		t.Fatalf("unexpected limit without a deadline: %v, clamped=%v", d, clamped)
	}
	deadline := time.Now().Add(time.Minute).Unix()
	if d, clamped := clampMaxDuration(deadline, 0); !clamped || d <= 0 || d > time.Minute {
		t.Fatalf("task deadline should still apply: %v, clamped=%v", d, clamped)
	}
	for _, role := range []string{"worker", "planner"} {
		for _, clamped := range []bool{false, true} {
			st := wrapupSettlementForTask(role, nil, clamped)
			if st.MaxTurns != 10 {
				t.Errorf("%s wrap-up (clamped=%v) = %d turns, want 10", role, clamped, st.MaxTurns)
			}
		}
	}
	for _, role := range []string{"mainagent", "chat"} {
		if got := wrapupSettlement(role, nil).MaxTurns; got != 8 {
			t.Errorf("%s wrap-up = %d turns, want 8", role, got)
		}
	}
}

func TestChatAgentMultiTurnTranscriptAndSideQuestion(t *testing.T) {
	dataDir := t.TempDir()
	tx := transcript.NewStore(filepath.Join(dataDir, "transcripts"))

	prov := &stubProvider{
		handler: func(idx int, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			switch idx {
			case 0:
				return llm.Message{
					Role: llm.RoleAssistant,
					Content: []llm.ContentBlock{{
						Type:  llm.BlockToolUse,
						ID:    "tu_write_1",
						Name:  "Write",
						Input: json.RawMessage(`{"file_path":"note.txt","content":"alpha-42"}`),
					}},
				}, "tool_use", llm.Usage{InputTokens: 20, OutputTokens: 10}, nil
			case 1:
				return llm.Message{
					Role:    llm.RoleAssistant,
					Content: []llm.ContentBlock{llm.TextBlock("Saved alpha-42 to note.txt")},
				}, "end_turn", llm.Usage{InputTokens: 30, OutputTokens: 8}, nil
			default:
				// Verify turn-2 sees turn-1 message in history!
				var seenTurn1 bool
				for _, m := range req.Messages {
					if strings.Contains(m.Text(), "Saved alpha-42") {
						seenTurn1 = true
					}
				}
				if !seenTurn1 {
					return llm.Message{}, "", llm.Usage{}, fmt.Errorf("missing turn 1 context in turn 2 messages")
				}
				return llm.Message{
					Role:    llm.RoleAssistant,
					Content: []llm.ContentBlock{llm.TextBlock("Confirmed from history: alpha-42")},
				}, "end_turn", llm.Usage{InputTokens: 40, OutputTokens: 9}, nil
			}
		},
	}

	var mu sync.Mutex
	var acts []db.Activity
	chat := NewChatAgent(ChatConfig{
		Provider:    prov,
		Model:       "stub-model",
		DataDir:     dataDir,
		Transcripts: tx,
	})
	ctx := context.Background()
	r1, err := chat.Chat(ctx, 0, 101, "assistant", "Please save alpha-42", 8, time.Minute, func(a db.Activity) {
		mu.Lock()
		acts = append(acts, a)
		mu.Unlock()
	})
	if err != nil || !strings.Contains(r1, "alpha-42") {
		t.Fatalf("turn 1 failed: err=%v reply=%q", err, r1)
	}
	r2, err := chat.Chat(ctx, 0, 101, "assistant", "What did you save?", 8, time.Minute, nil)
	if err != nil || !strings.Contains(r2, "Confirmed from history") {
		t.Fatalf("turn 2 resume failed: err=%v reply=%q", err, r2)
	}

	var sawToolUse, sawToolResult, sawResult bool
	for _, a := range acts {
		switch a.Kind {
		case "tool_use":
			sawToolUse = true
		case "tool_result":
			sawToolResult = true
		case "result":
			sawResult = true
		}
	}
	if !sawToolUse || !sawToolResult || !sawResult {
		t.Fatalf("expected coalesced tool_use/tool_result/result activities, got %+v", acts)
	}

	// Verify sidequestion Answer captures context cleanly
	sqSvc := sidequestion.SideQuestionService{
		Provider: &stubProvider{
			handler: func(_ int, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
				return llm.Message{
					Role:    llm.RoleAssistant,
					Content: []llm.ContentBlock{llm.TextBlock("BTW: note.txt holds alpha-42")},
				}, "end_turn", llm.Usage{InputTokens: 12, OutputTokens: 6}, nil
			},
		},
	}
	ans, _, err := sqSvc.Respond(ctx, sidequestion.Snapshot{
		Parent:  sidequestion.Parent{ConversationID: 101},
		Model:   sidequestion.Model{Model: "stub-model", WindowTokens: 32000},
		Request: llm.CompletionRequest{Messages: []llm.Message{llm.UserText("Saved alpha-42")}},
	}, "Which file?", sidequestion.Replay{}, sidequestion.ContextOptions{OutputTokens: 256}, nil)
	if err != nil || !strings.Contains(ans.Text, "alpha-42") {
		t.Fatalf("side question failed: err=%v ans=%+v", err, ans)
	}
	_ = acperm.ModeBypass
}

type memGraphStore struct {
	mu          sync.Mutex
	desc, goal  string
	nextID      int64
	nodes       []*db.ExplorationNode
	edges       []db.ExplorationEdge
	constraints []db.TaskConstraint
	activities  []db.Activity
}

func newMemGraphStore(desc, goal string) *memGraphStore {
	return &memGraphStore{desc: desc, goal: goal, nextID: 10}
}

func (m *memGraphStore) Root(context.Context) (string, string, error) { return m.desc, m.goal, nil }
func (m *memGraphStore) OriginFactID(context.Context) (int64, error)  { return 1, nil }
func (m *memGraphStore) ListNodes(context.Context) ([]*db.ExplorationNode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*db.ExplorationNode(nil), m.nodes...), nil
}
func (m *memGraphStore) GetNode(_ context.Context, id int64) (*db.ExplorationNode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range m.nodes {
		if n.ID == id {
			return n, nil
		}
	}
	return nil, nil
}
func (m *memGraphStore) ListEdges(context.Context) ([]db.ExplorationEdge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]db.ExplorationEdge(nil), m.edges...), nil
}
func (m *memGraphStore) ListConstraints(context.Context) ([]db.TaskConstraint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]db.TaskConstraint(nil), m.constraints...), nil
}
func (m *memGraphStore) CoveredMembers(context.Context) (map[int64]int64, error) {
	return map[int64]int64{}, nil
}
func (m *memGraphStore) AddNode(_ context.Context, kind string, payload map[string]any, priority int, state, origin string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, _ := json.Marshal(payload)
	if kind == db.NodeKindIntent && payload["review_of"] != nil {
		var spec db.EvidenceFields
		if err := json.Unmarshal(raw, &spec); err != nil {
			return 0, err
		}
		if err := db.IndexEvidence(m.nodes, m.edges).CheckReview(spec.ReviewGoal, spec.ReviewOf); err != nil {
			return 0, err
		}
		m.edges = append(m.edges, db.ExplorationEdge{SrcID: spec.ReviewGoal, DstID: m.nextID + 1, Rel: db.RelSpawns})
	}
	m.nextID++
	m.nodes = append(m.nodes, &db.ExplorationNode{ID: m.nextID, Kind: kind, Payload: raw, Priority: priority, State: state, Origin: origin})
	return m.nextID, nil
}
func (m *memGraphStore) Link(_ context.Context, srcID, dstID int64, rel string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.edges = append(m.edges, db.ExplorationEdge{SrcID: srcID, DstID: dstID, Rel: rel})
	return nil
}
func (m *memGraphStore) RecordWorkerFact(ctx context.Context, intent int64, owner string, payload map[string]any) (int64, error) {
	id, err := m.AddNode(ctx, db.NodeKindFact, payload, 0, db.StateFactConfirmed, owner)
	if err != nil {
		return 0, err
	}
	return id, m.Link(ctx, intent, id, db.RelYields)
}

func (m *memGraphStore) ProveGoal(ctx context.Context, goal int64, ids []int64, summary string) error {
	if err := db.IndexEvidence(m.nodes, m.edges).CheckProof(goal, ids); err != nil {
		return err
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		if !seen[id] {
			_ = m.Link(ctx, id, goal, db.RelProves)
			seen[id] = true
		}
	}
	return m.UpdateGoalState(ctx, goal, db.StateGoalMet, summary)
}

func (m *memGraphStore) UpdateGoalState(_ context.Context, goalID int64, state, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range m.nodes {
		if n.ID == goalID && n.Kind == db.NodeKindGoal {
			n.State = state
		}
	}
	return nil
}
func (m *memGraphStore) AddConstraint(_ context.Context, mode, rule string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	m.constraints = append(m.constraints, db.TaskConstraint{ID: m.nextID, Mode: mode, Rule: rule})
	return m.nextID, nil
}
func (m *memGraphStore) IntentSummary(ctx context.Context, intent int64) (db.IntentSummary, error) {
	acts, err := m.IntentActivityPage(ctx, intent, 0, 1<<30)
	var s db.IntentSummary
	for _, a := range acts {
		s.Count++
		s.Latest = a.Summary
		if a.IsError {
			s.LastError = a.Summary
		}
		if a.Kind == "text" || a.Kind == "result" {
			s.Output = a.Detail
			if s.Output == "" {
				s.Output = a.Summary
			}
		}
	}
	return s, err
}
func (m *memGraphStore) IntentActivityPage(_ context.Context, intentID, before int64, limit int) ([]db.Activity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []db.Activity
	for _, a := range m.activities {
		if a.NodeID != nil && *a.NodeID == intentID && (before == 0 || a.ID < before) && a.Kind != "usage" && a.Kind != "model" {
			out = append(out, a)
		}
	}
	return out[max(0, len(out)-limit):], nil
}
func (m *memGraphStore) SearchActivities(_ context.Context, query string, excludeNodeID int64, _ int) ([]db.Activity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []db.Activity
	for _, a := range m.activities {
		if excludeNodeID > 0 && a.NodeID != nil && *a.NodeID == excludeNodeID {
			continue
		}
		if strings.Contains(strings.ToLower(a.Summary+a.Detail), strings.ToLower(query)) {
			out = append(out, a)
		}
	}
	return out, nil
}

func TestGraphOverviewBudgetProveGoalAndTraceIsolation(t *testing.T) {
	gs := newMemGraphStore("Inspect repo", "Produce audit")
	gRaw, _ := json.Marshal(map[string]any{"summary": "Verify build passes"})
	fRaw, _ := json.Marshal(map[string]any{"summary": "Build green", "evidence": "build.log", "detail": strings.Repeat("detail-x ", 80)})
	gs.nodes = []*db.ExplorationNode{
		{ID: 2, Kind: db.NodeKindGoal, State: db.StateGoalOpen, Payload: gRaw},
		{ID: 3, Kind: db.NodeKindFact, State: db.StateFactConfirmed, Payload: fRaw},
		{ID: 4, Kind: db.NodeKindIntent, State: db.StateIntentDone, Payload: gRaw},
	}
	gs.edges = []db.ExplorationEdge{{SrcID: 4, DstID: 3, Rel: db.RelYields}}
	id4 := int64(4)
	id5 := int64(5)
	gs.activities = []db.Activity{
		{ID: 1, NodeID: &id4, Kind: "result", Summary: "token match in intent 4", Detail: "Found alpha-token in build.log"},
		{ID: 2, NodeID: &id5, Kind: "tool_result", Summary: "token match in caller 5", Detail: "self trace alpha-token"},
	}

	ov, err := BuildGraphOverview(context.Background(), gs, 40)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ov, "truncated") {
		t.Fatalf("expected budgeted overview truncation marker, got:\n%s", ov)
	}

	ts := NewToolSet(gs, "work#2")
	ts.SetOwnerNode(5)

	// search_all_worker_traces excludes ownerNode=5
	resSearch, err := ts.searchAllWorkerTracesTool().Call(context.Background(), json.RawMessage(`{"query":"alpha-token"}`), nil)
	if err != nil || resSearch.IsError {
		t.Fatalf("search failed: %+v err=%v", resSearch, err)
	}
	if !strings.Contains(resSearch.Flatten(), "intent 4") || strings.Contains(resSearch.Flatten(), "caller 5") {
		t.Fatalf("expected trace exclusion of caller 5, got: %s", resSearch.Flatten())
	}

	// node_detail returns full untruncated payload
	resDetail, err := ts.nodeDetailTool().Call(context.Background(), json.RawMessage(`{"node_id":3}`), nil)
	if err != nil || resDetail.IsError || !strings.Contains(resDetail.Flatten(), "detail-x") {
		t.Fatalf("node_detail unexpected: %+v err=%v", resDetail, err)
	}

	// prove_goal writes RelProves edge and marks goal met
	resProve, err := ts.proveGoalTool().Call(context.Background(), json.RawMessage(`{"goal_id":2,"fact_ids":[3],"summary":"verified"}`), nil)
	if err != nil || resProve.IsError {
		t.Fatalf("prove_goal failed: %+v err=%v", resProve, err)
	}
	n2, _ := gs.GetNode(context.Background(), 2)
	if n2.State != db.StateGoalMet || len(gs.edges) != 2 || gs.edges[1].Rel != db.RelProves {
		t.Fatalf("prove_goal state/edge mismatch: node=%+v edges=%+v", n2, gs.edges)
	}

	// buildPlannerWakePrompt injects overview and worker output snippet
	wake := buildPlannerWakePrompt(context.Background(), gs, []TriggerEvent{{Kind: "done", IntentID: 4, Detail: "finished"}}, false, nil)
	if !strings.Contains(wake, "Found alpha-token in build.log") || !strings.Contains(wake, "Current Graph Overview") {
		t.Fatalf("expected wake prompt to include output snippet and graph overview:\n%s", wake)
	}

	// sidequestion Parent.Key isolates planner vs mainagent vs legacy
	pPlan := sidequestion.Parent{TaskID: 9, ExplorationID: 9, Role: "planner"}
	pMain := sidequestion.Parent{TaskID: 9, ExplorationID: 9, Role: "mainagent"}
	pLegacy := sidequestion.Parent{TaskID: 9, ExplorationID: 9}
	if pPlan.Key() == pMain.Key() || pLegacy.Key() != "task-9-exp-9-main" {
		t.Fatalf("unexpected sidequestion keys: planner=%q main=%q legacy=%q", pPlan.Key(), pMain.Key(), pLegacy.Key())
	}
}

func TestUntrustedArtifactPromptGuards(t *testing.T) {
	for _, kw := range []string{"pickle.load(s)", "pickletools.dis", "__pycache__/*.pyc", "add_hint"} {
		if !strings.Contains(workerDefaultPrompt, kw) {
			t.Errorf("workerDefaultPrompt missing untrusted artifact guard keyword %q", kw)
		}
	}
	for _, kw := range []string{"__pycache__/*.pyc", "private SDK", "static inspection", "pause_for_operator"} {
		if !strings.Contains(plannerDefaultPrompt, kw) {
			t.Errorf("plannerDefaultPrompt missing untrusted artifact guard keyword %q", kw)
		}
	}
}
