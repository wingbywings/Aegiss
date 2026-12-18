package agentrt

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

type memCompactionStore struct {
	mu      sync.Mutex
	expID   int64
	round   int64
	nextID  int64
	nodes   []*db.ExplorationNode
	edges   []db.ExplorationEdge
	stamps  map[int64]*int64
	covered map[int64]int64
}

func newMemCompactionStore(expID int64) *memCompactionStore {
	return &memCompactionStore{
		expID:   expID,
		nextID:  100,
		stamps:  map[int64]*int64{},
		covered: map[int64]int64{},
	}
}

func (m *memCompactionStore) ID() int64 { return m.expID }

func (m *memCompactionStore) BumpRound(context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.round++
	return m.round, nil
}

func (m *memCompactionStore) ListNodes(context.Context) ([]*db.ExplorationNode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*db.ExplorationNode, len(m.nodes))
	copy(out, m.nodes)
	return out, nil
}

func (m *memCompactionStore) ListEdges(context.Context) ([]db.ExplorationEdge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]db.ExplorationEdge, len(m.edges))
	copy(out, m.edges)
	return out, nil
}

func (m *memCompactionStore) ColdStamps(context.Context) (map[int64]*int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[int64]*int64{}
	for k, v := range m.stamps {
		if v != nil {
			cp := *v
			out[k] = &cp
		}
	}
	return out, nil
}

func (m *memCompactionStore) ApplyStampOps(_ context.Context, ops []db.StampOp) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range ops {
		if o.Set {
			v := o.Round
			m.stamps[o.ID] = &v
		} else {
			m.stamps[o.ID] = nil
		}
	}
	return nil
}

func (m *memCompactionStore) CoveredMembers(context.Context) (map[int64]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[int64]int64{}
	for k, v := range m.covered {
		out[k] = v
	}
	return out, nil
}

func (m *memCompactionStore) ActiveDigests(context.Context) ([]*db.ExplorationNode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*db.ExplorationNode
	for _, n := range m.nodes {
		if n.Kind == db.NodeKindDigest && n.State == db.StateDigestActive {
			out = append(out, n)
		}
	}
	return out, nil
}

func (m *memCompactionStore) ContentVersions(context.Context) (map[int64]int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[int64]int{}
	for _, n := range m.nodes {
		out[n.ID] = n.ContentVersion
	}
	return out, nil
}

func (m *memCompactionStore) AddDigest(_ context.Context, payload map[string]any, memberIDs []int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	id := m.nextID
	raw, _ := json.Marshal(payload)
	m.nodes = append(m.nodes, &db.ExplorationNode{
		ID: id, ExplorationID: m.expID, Kind: db.NodeKindDigest, State: db.StateDigestActive, Payload: raw,
	})
	for _, mid := range memberIDs {
		m.edges = append(m.edges, db.ExplorationEdge{ExplorationID: m.expID, SrcID: id, Rel: db.RelCovers, DstID: mid})
		m.covered[mid] = id
	}
	return id, nil
}

func (m *memCompactionStore) SupersedeDigests(_ context.Context, ids []int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sup := map[int64]bool{}
	for _, id := range ids {
		sup[id] = true
	}
	for _, n := range m.nodes {
		if sup[n.ID] {
			n.State = db.StateDigestSuperseded
		}
	}
	for mid, did := range m.covered {
		if sup[did] {
			delete(m.covered, mid)
		}
	}
	return nil
}

func (m *memCompactionStore) DigestMembers(_ context.Context, digestID int64) ([]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []int64
	for _, e := range m.edges {
		if e.SrcID == digestID && e.Rel == db.RelCovers {
			out = append(out, e.DstID)
		}
	}
	return out, nil
}

func TestCompactorSingletonCooldownAndProviderUpdate(t *testing.T) {
	c := NewCompactor(nil, "m1")
	c.cooldown = 50 * time.Millisecond
	p2 := &stubProvider{}
	c.SetProvider(p2, "m2")
	gotP, gotM := c.provider()
	if gotP != p2 || gotM != "m2" {
		t.Fatalf("unexpected provider/model: %v %q", gotP, gotM)
	}
	if !c.tryStart(7, func() {}) {
		t.Fatal("first tryStart should succeed")
	}
	if c.tryStart(7, func() {}) {
		t.Fatal("concurrent tryStart for same exp should fail")
	}
	c.finish(7)
	if c.tryStart(7, func() {}) {
		t.Fatal("tryStart within cooldown should fail")
	}
	time.Sleep(60 * time.Millisecond)
	if !c.tryStart(7, func() {}) {
		t.Fatal("tryStart after cooldown should succeed")
	}
	c.finish(7)
}

func TestCompactorMinorRespectsColdRoundsAndMajorPreservesOldDigestsOnError(t *testing.T) {
	store := newMemCompactionStore(1)
	rawDone, _ := json.Marshal(map[string]any{"summary": "done work"})
	rawFact, _ := json.Marshal(map[string]any{"summary": "verified fact"})
	store.nodes = []*db.ExplorationNode{
		{ID: 1, Kind: db.NodeKindFact, State: db.StateFactOrigin, ContentVersion: 1},
		{ID: 2, Kind: db.NodeKindIntent, State: db.StateIntentDone, Payload: rawDone, ContentVersion: 1},
		{ID: 3, Kind: db.NodeKindFact, State: db.StateFactConfirmed, Payload: rawFact, ContentVersion: 1},
	}
	store.edges = []db.ExplorationEdge{
		{SrcID: 1, Rel: db.RelSpawns, DstID: 2},
		{SrcID: 2, Rel: db.RelYields, DstID: 3},
	}
	// Stamped cold at round 1
	r1 := int64(1)
	store.stamps[2] = &r1
	store.stamps[3] = &r1

	calls := 0
	prov := &stubProvider{
		handler: func(int, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			calls++
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("Consolidated summary")}}, "end_turn", llm.Usage{}, nil
		},
	}
	c := NewCompactor(prov, "m1")

	// Round 4 (< 1 + R=6): minor MUST NOT compact yet.
	c.minor(context.Background(), store, 4)
	if calls != 0 {
		t.Fatalf("expected minor at round 4 to respect R=6, got %d LLM calls", calls)
	}
	// Round 7 (>= 1 + 6): minor compacts 2 & 3 into 1 digest.
	c.minor(context.Background(), store, 7)
	active, _ := store.ActiveDigests(context.Background())
	if len(active) != 1 || calls != 1 {
		t.Fatalf("expected 1 digest after round 7, active=%d calls=%d", len(active), calls)
	}

	// Add a second active digest and test major failure safety.
	if _, err := store.AddDigest(context.Background(), map[string]any{"summary": "d2", "member_ids": []int64{4, 5}, "generation": 1}, []int64{4, 5}); err != nil {
		t.Fatal(err)
	}
	failProv := &stubProvider{
		handler: func(int, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			return llm.Message{}, "", llm.Usage{}, errors.New("llm down")
		},
	}
	c.SetProvider(failProv, "m1")
	c.major(context.Background(), store, 8)
	activeAfterFail, _ := store.ActiveDigests(context.Background())
	if len(activeAfterFail) != 2 {
		t.Fatalf("expected old digests preserved when major LLM fails, got %d", len(activeAfterFail))
	}

	// Now succeed on major and verify generation increments and old digests supersede.
	c.SetProvider(prov, "m1")
	c.major(context.Background(), store, 9)
	activeAfterOK, _ := store.ActiveDigests(context.Background())
	if len(activeAfterOK) != 1 {
		t.Fatalf("expected 1 consolidated active digest, got %d", len(activeAfterOK))
	}
	var payload map[string]any
	_ = json.Unmarshal(activeAfterOK[0].Payload, &payload)
	if gen, _ := payload["generation"].(float64); int(gen) != 2 {
		t.Fatalf("expected generation=2, got %v", payload["generation"])
	}
}
