package agentrt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

type cgNode struct {
	ID    int64
	Kind  string
	State string
}

type cgEdge struct {
	From int64
	Rel  string
	To   int64
}

type coldParams struct {
	R int
	K int
}

func defaultColdParams() coldParams { return coldParams{R: 6, K: 2} }

type coldGraph struct {
	nodes    map[int64]cgNode
	children map[int64][]int64
	parents  map[int64][]int64
}

func newColdGraph(nodes []cgNode, edges []cgEdge) *coldGraph {
	g := &coldGraph{
		nodes:    make(map[int64]cgNode, len(nodes)),
		children: map[int64][]int64{},
		parents:  map[int64][]int64{},
	}
	for _, n := range nodes {
		g.nodes[n.ID] = n
	}
	for _, e := range edges {
		if e.Rel == db.RelCovers {
			continue
		}
		if _, ok := g.nodes[e.From]; !ok {
			continue
		}
		if _, ok := g.nodes[e.To]; !ok {
			continue
		}
		g.children[e.From] = append(g.children[e.From], e.To)
		g.parents[e.To] = append(g.parents[e.To], e.From)
	}
	return g
}

func isLiveIntent(n cgNode) bool {
	if n.Kind != db.NodeKindIntent {
		return false
	}
	switch n.State {
	case db.StateIntentOpen, db.StateIntentRunning, db.StateIntentPaused:
		return true
	}
	return false
}

func foldableKind(k string) bool { return k == db.NodeKindIntent || k == db.NodeKindFact }

func (g *coldGraph) hotSet() map[int64]bool {
	hot := map[int64]bool{}
	var stack []int64
	for _, n := range g.nodes {
		if isLiveIntent(n) {
			stack = append(stack, n.ID)
		}
	}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if hot[id] {
			continue
		}
		hot[id] = true
		stack = append(stack, g.parents[id]...)
	}
	for _, n := range g.nodes {
		if isLiveIntent(n) {
			for _, c := range g.children[n.ID] {
				hot[c] = true
			}
		}
	}
	return hot
}

func (g *coldGraph) structuralCold(hot map[int64]bool) map[int64]bool {
	cold := map[int64]bool{}
	for id, n := range g.nodes {
		if foldableKind(n.Kind) && !hot[id] {
			cold[id] = true
		}
	}
	return cold
}

func computeStampOps(structCold map[int64]bool, stamps map[int64]*int64, round int64) []db.StampOp {
	var ops []db.StampOp
	for id, isCold := range structCold {
		st := stamps[id]
		if isCold && st == nil {
			ops = append(ops, db.StampOp{ID: id, Set: true, Round: round})
		} else if !isCold && st != nil {
			ops = append(ops, db.StampOp{ID: id, Set: false})
		}
	}
	for id, st := range stamps {
		if !structCold[id] && st != nil {
			ops = append(ops, db.StampOp{ID: id, Set: false})
		}
	}
	return ops
}

func applyStampsInPlace(stamps map[int64]*int64, ops []db.StampOp) {
	for _, o := range ops {
		if o.Set {
			v := o.Round
			stamps[o.ID] = &v
		} else {
			stamps[o.ID] = nil
		}
	}
}

func (g *coldGraph) eligibleCold(structCold map[int64]bool, stamps map[int64]*int64, round int64, p coldParams) map[int64]bool {
	out := map[int64]bool{}
	for id := range structCold {
		st := stamps[id]
		if st != nil && round-*st >= int64(p.R) {
			out[id] = true
		}
	}
	return out
}

// groupCold groups eligible cold nodes into connected blocks (>= K nodes) and
// returns sorted member slices.
func (g *coldGraph) groupCold(elig map[int64]bool, k int) [][]int64 {
	if k <= 1 {
		k = 2
	}
	visited := map[int64]bool{}
	var components [][]int64

	var ids []int64
	for id := range elig {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	for _, start := range ids {
		if visited[start] {
			continue
		}
		var comp []int64
		queue := []int64{start}
		visited[start] = true
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			comp = append(comp, cur)
			for _, nb := range append(append([]int64(nil), g.children[cur]...), g.parents[cur]...) {
				if elig[nb] && !visited[nb] {
					visited[nb] = true
					queue = append(queue, nb)
				}
			}
		}
		sort.Slice(comp, func(i, j int) bool { return comp[i] < comp[j] })
		if len(comp) >= k {
			components = append(components, comp)
		}
	}
	return components
}

func digestSignature(members []int64, versions map[int64]int) string {
	sorted := append([]int64(nil), members...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	h := sha256.New()
	for _, id := range sorted {
		fmt.Fprintf(h, "%d:%d;", id, versions[id])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func loadColdGraph(ctx context.Context, ts *db.ExplorationStore) (*coldGraph, []*db.ExplorationNode, error) {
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
