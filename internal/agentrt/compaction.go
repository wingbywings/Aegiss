package agentrt

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

type compactionStore interface {
	ID() int64
	BumpRound(ctx context.Context) (int64, error)
	ListNodes(ctx context.Context) ([]*db.ExplorationNode, error)
	ListEdges(ctx context.Context) ([]db.ExplorationEdge, error)
	ColdStamps(ctx context.Context) (map[int64]*int64, error)
	ApplyStampOps(ctx context.Context, ops []db.StampOp) error
	CoveredMembers(ctx context.Context) (map[int64]int64, error)
	ActiveDigests(ctx context.Context) ([]*db.ExplorationNode, error)
	ContentVersions(ctx context.Context) (map[int64]int, error)
	AddDigest(ctx context.Context, payload map[string]any, memberIDs []int64) (int64, error)
	SupersedeDigests(ctx context.Context, ids []int64) error
	DigestMembers(ctx context.Context, digestID int64) ([]int64, error)
}

// Compactor performs background cold-node compaction for exploration graphs.
type Compactor struct {
	prov     llm.Provider
	model    string
	params   coldParams
	n, m     int
	cooldown time.Duration
	maxDur   time.Duration

	mu      sync.Mutex
	running map[int64]*compactionJob
	lastRun map[int64]time.Time
}

func NewCompactor(prov llm.Provider, model string) *Compactor {
	return &Compactor{
		prov:     prov,
		model:    model,
		params:   defaultColdParams(),
		n:        20,
		m:        8,
		cooldown: 60 * time.Second,
		maxDur:   5 * time.Minute,
		running:  map[int64]*compactionJob{},
		lastRun:  map[int64]time.Time{},
	}
}

// SetProvider updates the active LLM provider/model on a long-lived Compactor
// without resetting per-exploration cooldown or concurrency guards.
func (c *Compactor) SetProvider(prov llm.Provider, model string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if prov != nil {
		c.prov = prov
	}
	if model != "" {
		c.model = model
	}
	c.mu.Unlock()
}

func (c *Compactor) provider() (llm.Provider, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.prov, c.model
}

type compactionJob struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Stop joins detached summarization after the planner has stopped admitting rounds.
func (c *Compactor) Stop(expID int64) {
	c.mu.Lock()
	job := c.running[expID]
	c.mu.Unlock()
	if job != nil {
		job.cancel()
		<-job.done
	}
	c.mu.Lock()
	delete(c.lastRun, expID)
	c.mu.Unlock()
}

func (c *Compactor) tryStart(expID int64, cancel context.CancelFunc) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running[expID] != nil {
		return false
	}
	if last, ok := c.lastRun[expID]; ok && time.Since(last) < c.cooldown {
		return false
	}
	c.running[expID] = &compactionJob{cancel: cancel, done: make(chan struct{})}
	return true
}

func (c *Compactor) finish(expID int64) {
	c.mu.Lock()
	close(c.running[expID].done)
	delete(c.running, expID)
	c.lastRun[expID] = time.Now()
	c.mu.Unlock()
}

func (c *Compactor) OnPlannerRound(ctx context.Context, ts *db.ExplorationStore) {
	c.OnPlannerRoundWithLocale(ctx, ts, "")
}

func (c *Compactor) OnPlannerRoundWithLocale(ctx context.Context, ts *db.ExplorationStore, locale string) {
	if ts == nil {
		return
	}
	c.onPlannerRound(ctx, ts, locale)
}

func (c *Compactor) onPlannerRound(ctx context.Context, ts compactionStore, locale string) {
	prov, _ := c.provider()
	if c == nil || prov == nil || ts == nil {
		return
	}
	round, uncompressed, activeDigests, err := c.maintain(ctx, ts)
	if err != nil {
		log.Printf("[compaction] maintain exp=%d: %v", ts.ID(), err)
		return
	}
	needMinor := uncompressed >= c.n
	needMajor := activeDigests >= c.m
	if !needMinor && !needMajor {
		return
	}
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.maxDur)
	if !c.tryStart(ts.ID(), cancel) {
		cancel()
		return
	}
	go func() {
		defer c.finish(ts.ID())
		defer cancel()
		bg = transcript.WithSessionID(bg, fmt.Sprintf("exp%d-compactor", ts.ID()))
		if needMajor {
			c.majorWithLocale(bg, ts, round, locale)
		} else {
			c.minorWithLocale(bg, ts, round, locale)
		}
	}()
}

func (c *Compactor) maintain(ctx context.Context, ts compactionStore) (round int64, uncompressed, activeDigests int, err error) {
	round, err = ts.BumpRound(ctx)
	if err != nil {
		return
	}
	g, _, err := loadColdGraphFromStore(ctx, ts)
	if err != nil {
		return
	}
	stamps, err := ts.ColdStamps(ctx)
	if err != nil {
		return
	}
	hot := g.hotSet()
	structCold := g.structuralCold(hot)
	ops := computeStampOps(structCold, stamps, round)
	if err = ts.ApplyStampOps(ctx, ops); err != nil {
		return
	}
	applyStampsInPlace(stamps, ops)
	elig := g.eligibleCold(structCold, stamps, round, c.params)
	covered, err := ts.CoveredMembers(ctx)
	if err != nil {
		return
	}
	for id := range elig {
		if _, ok := covered[id]; !ok {
			uncompressed++
		}
	}
	ad, err := ts.ActiveDigests(ctx)
	if err != nil {
		return
	}
	activeDigests = len(ad)
	return
}

func (c *Compactor) minor(ctx context.Context, ts compactionStore, round int64) {
	c.minorWithLocale(ctx, ts, round, "")
}

func (c *Compactor) minorWithLocale(ctx context.Context, ts compactionStore, round int64, locale string) {
	g, nodes, err := loadColdGraphFromStore(ctx, ts)
	if err != nil {
		return
	}
	stamps, err := ts.ColdStamps(ctx)
	if err != nil {
		return
	}
	covered, err := ts.CoveredMembers(ctx)
	if err != nil {
		return
	}
	if round <= 0 {
		for _, st := range stamps {
			if st != nil && *st > round {
				round = *st
			}
		}
	}
	elig := g.eligibleCold(g.structuralCold(g.hotSet()), stamps, round, c.params)
	uncovered := map[int64]bool{}
	for id := range elig {
		if _, ok := covered[id]; !ok {
			uncovered[id] = true
		}
	}
	blocks := g.groupCold(uncovered, c.params.K)
	if len(blocks) == 0 {
		return
	}
	versions, _ := ts.ContentVersions(ctx)
	existingActive, _ := ts.ActiveDigests(ctx)
	activeSigs := map[string]bool{}
	for _, d := range existingActive {
		var p map[string]any
		_ = json.Unmarshal(d.Payload, &p)
		if sig, _ := p["signature"].(string); sig != "" {
			activeSigs[sig] = true
		}
	}
	byID := map[int64]*db.ExplorationNode{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	for _, blk := range blocks {
		if ctx.Err() != nil {
			return
		}
		// Commit-time liveness recheck before spending LLM tokens
		freshG, _, err := loadColdGraphFromStore(ctx, ts)
		if err != nil {
			continue
		}
		freshHot := freshG.hotSet()
		live := make([]int64, 0, len(blk))
		for _, id := range blk {
			if !freshHot[id] {
				live = append(live, id)
			}
		}
		if len(live) < c.params.K {
			continue
		}
		sig := digestSignature(live, versions)
		if activeSigs[sig] {
			continue
		}
		summary := c.summarizeBlock(ctx, live, byID, locale)
		if summary == "" {
			continue
		}
		// Re-check liveness after LLM call
		freshG2, _, err := loadColdGraphFromStore(ctx, ts)
		if err != nil {
			continue
		}
		freshHot2 := freshG2.hotSet()
		live2 := make([]int64, 0, len(live))
		for _, id := range live {
			if !freshHot2[id] {
				live2 = append(live2, id)
			}
		}
		if len(live2) < c.params.K {
			continue
		}
		sig2 := digestSignature(live2, versions)
		if activeSigs[sig2] {
			continue
		}
		if _, err := ts.AddDigest(ctx, map[string]any{
			"summary":    summary,
			"member_ids": live2,
			"generation": 1,
			"signature":  sig2,
		}, live2); err == nil {
			activeSigs[sig2] = true
		}
	}
}

// major consolidates active digests into a next-generation digest and only
// supersedes the previous digests AFTER the new consolidated digest is stored.
func (c *Compactor) major(ctx context.Context, ts compactionStore, round int64) {
	c.majorWithLocale(ctx, ts, round, "")
}

func (c *Compactor) majorWithLocale(ctx context.Context, ts compactionStore, round int64, locale string) {
	active, err := ts.ActiveDigests(ctx)
	if err != nil || len(active) < 2 {
		c.minorWithLocale(ctx, ts, round, locale)
		return
	}
	freshG, _, err := loadColdGraphFromStore(ctx, ts)
	if err != nil {
		return
	}
	freshHot := freshG.hotSet()

	maxGen := 1
	memberSet := map[int64]bool{}
	oldIDs := make([]int64, 0, len(active))
	for _, d := range active {
		oldIDs = append(oldIDs, d.ID)
		var p map[string]any
		_ = json.Unmarshal(d.Payload, &p)
		if g, ok := p["generation"].(float64); ok && int(g) > maxGen {
			maxGen = int(g)
		}
		members, merr := ts.DigestMembers(ctx, d.ID)
		if merr == nil && len(members) > 0 {
			for _, m := range members {
				if !freshHot[m] {
					memberSet[m] = true
				}
			}
			continue
		}
		if rawIDs, ok := p["member_ids"].([]any); ok {
			for _, raw := range rawIDs {
				if fid, ok := raw.(float64); ok {
					m := int64(fid)
					if !freshHot[m] {
						memberSet[m] = true
					}
				}
			}
		}
	}

	if len(memberSet) > 0 {
		members := make([]int64, 0, len(memberSet))
		for id := range memberSet {
			members = append(members, id)
		}
		sort.Slice(members, func(i, j int) bool { return members[i] < members[j] })
		summary := c.summarizeDigests(ctx, active, locale)
		if summary != "" {
			versions, _ := ts.ContentVersions(ctx)
			sig := digestSignature(members, versions)
			if _, err := ts.AddDigest(ctx, map[string]any{
				"summary":    summary,
				"member_ids": members,
				"generation": maxGen + 1,
				"signature":  sig,
			}, members); err == nil {
				_ = ts.SupersedeDigests(ctx, oldIDs)
			}
		}
	}
	c.minorWithLocale(ctx, ts, round, locale)
}

func compactionLanguageInstruction(locale string) string {
	if NormalizeLocale(locale) == "zh" {
		return " Write the summary in Simplified Chinese while keeping exact identifiers, paths, and verbatim evidence unchanged."
	}
	return " Write the summary in the language of the nodes while keeping exact identifiers, paths, and verbatim evidence unchanged."
}

func (c *Compactor) summarizeDigests(ctx context.Context, digests []*db.ExplorationNode, locale string) string {
	prov, _ := c.provider()
	if prov == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("Consolidate the following exploration digests into one concise, cohesive summary (3-5 sentences) preserving all verified key facts and outcomes." + compactionLanguageInstruction(locale) + "\n")
	for _, d := range digests {
		if d == nil {
			continue
		}
		var p map[string]any
		_ = json.Unmarshal(d.Payload, &p)
		fmt.Fprintf(&b, "- [digest#%d] %v\n", d.ID, p["summary"])
	}
	msg, _, _, err := prov.Complete(ctx, llm.CompletionRequest{
		Messages: []llm.Message{llm.UserText(b.String())},
	})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(msg.Text())
}

func (c *Compactor) summarizeBlock(ctx context.Context, ids []int64, byID map[int64]*db.ExplorationNode, locale string) string {
	prov, _ := c.provider()
	if prov == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("Summarize the following completed exploration nodes concisely in 2-4 sentences, preserving key findings and outcomes." + compactionLanguageInstruction(locale) + "\n")
	for _, id := range ids {
		n := byID[id]
		if n == nil {
			continue
		}
		var p map[string]any
		_ = json.Unmarshal(n.Payload, &p)
		fmt.Fprintf(&b, "- [%s#%d state=%s] %v\n", n.Kind, n.ID, n.State, p["summary"])
	}
	msg, _, _, err := prov.Complete(ctx, llm.CompletionRequest{
		Messages: []llm.Message{llm.UserText(b.String())},
	})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(msg.Text())
}

func loadColdGraphFromStore(ctx context.Context, ts compactionStore) (*coldGraph, []*db.ExplorationNode, error) {
	nodes, err := ts.ListNodes(ctx)
	if err != nil {
		return nil, nil, err
	}
	edges, err := ts.ListEdges(ctx)
	if err != nil {
		return nil, nil, err
	}
	cgNodes := make([]cgNode, 0, len(nodes))
	for _, n := range nodes {
		cgNodes = append(cgNodes, cgNode{ID: n.ID, Kind: n.Kind, State: n.State})
	}
	cgEdges := make([]cgEdge, 0, len(edges))
	for _, e := range edges {
		cgEdges = append(cgEdges, cgEdge{From: e.SrcID, Rel: e.Rel, To: e.DstID})
	}
	return newColdGraph(cgNodes, cgEdges), nodes, nil
}
