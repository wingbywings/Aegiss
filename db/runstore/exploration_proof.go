package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ReviewOf identifies a fact, not a worker slot. Reusing a slot for a new
// intent still creates a separate session and workspace.
type EvidenceFields struct {
	Receipts       []ExecutionReceipt `json:"receipts,omitempty"`
	Delivery       string             `json:"delivery,omitempty"`
	DeliveryDigest string             `json:"delivery_sha256,omitempty"`
	ReviewOf       int64              `json:"review_of"`
	ReviewGoal     int64              `json:"review_goal_id"`
	Result         string             `json:"review_result"`
	Evidence       string             `json:"evidence"`
	Confidence     string             `json:"confidence"`
}

type EvidenceGraph struct {
	nodes                   map[int64]*ExplorationNode
	fields                  map[int64]EvidenceFields
	source, review, verdict map[int64]int64
	proofs                  map[int64][]int64
}

func IndexEvidence(nodes []*ExplorationNode, edges []ExplorationEdge) *EvidenceGraph {
	g := &EvidenceGraph{nodes: map[int64]*ExplorationNode{}, fields: map[int64]EvidenceFields{}, source: map[int64]int64{}, review: map[int64]int64{}, verdict: map[int64]int64{}, proofs: map[int64][]int64{}}
	for _, n := range nodes {
		g.nodes[n.ID] = n
		if n.Kind != NodeKindIntent && n.Kind != NodeKindFact {
			continue
		}
		var v EvidenceFields
		if json.Unmarshal(n.Payload, &v) != nil {
			continue
		}
		g.fields[n.ID] = v
		if n.Kind == NodeKindIntent && v.ReviewGoal > 0 {
			g.review[v.ReviewGoal] = max(n.ID, g.review[v.ReviewGoal])
		}
	}
	for _, e := range edges {
		switch e.Rel {
		case RelYields:
			g.source[e.DstID] = e.SrcID
			if g.fields[e.DstID].Result != "" {
				g.verdict[e.SrcID] = max(e.DstID, g.verdict[e.SrcID])
			}
		case RelProves:
			g.proofs[e.DstID] = append(g.proofs[e.DstID], e.SrcID)
		}
	}
	return g
}

func (g *EvidenceGraph) observed(id int64) bool {
	n := g.nodes[id]
	v := g.fields[id]
	src := g.nodes[g.source[id]]
	return n != nil && n.Kind == NodeKindFact && n.State == StateFactConfirmed && (v.Confidence == "" || v.Confidence == "observed") &&
		strings.TrimSpace(v.Evidence) != "" && src != nil && src.Kind == NodeKindIntent && src.State == StateIntentDone && n.AttemptID == src.AttemptID && n.Revision == src.Revision
}

func (g *EvidenceGraph) CheckReview(goal, fact int64) error {
	n := g.nodes[goal]
	if n == nil || n.Kind != NodeKindGoal || (n.State != StateGoalOpen && n.State != StateGoalMet) || conditions(n).Pending || !g.observed(fact) || g.fields[g.source[fact]].ReviewOf != 0 {
		return errors.New("review requires an open parent goal and an observed fact from a completed work intent")
	}
	if r := g.nodes[g.review[goal]]; r != nil && (r.State == StateIntentOpen || r.State == StateIntentRunning || r.State == StateIntentPaused) {
		return errors.New("this goal already has a pending review")
	}
	return nil
}

// Both Planner proof submission and final settlement use the same rules.
// A failed review can be superseded by a new review after rework.
func (g *EvidenceGraph) CheckProof(goal int64, ids []int64) error {
	if n := g.nodes[goal]; n == nil || n.Kind != NodeKindGoal || len(ids) == 0 {
		return proofError("goal_invalid", "expected a task goal and supporting facts")
	}
	review := g.review[goal]
	target := g.fields[review].ReviewOf
	verdictID := g.verdict[review]
	original, verified := false, false
	for _, id := range ids {
		if !g.observed(id) {
			return proofError("observations_missing", "cite observed facts with evidence from completed intents in this task")
		}
		src := g.source[id]
		if g.fields[src].ReviewOf != 0 {
			if review == 0 || src != review {
				return proofError("review_stale", fmt.Sprintf("fact #%d is from review intent #%d, not the latest review intent #%d", id, src, review))
			}
			if verdictID == 0 || g.fields[verdictID].Result != "passed" {
				return proofError("review_stale", fmt.Sprintf("the latest review intent #%d has not passed (verdict fact #%d)", review, verdictID))
			}
			if g.fields[id].ReviewOf != target {
				return proofError("review_stale", fmt.Sprintf("review fact #%d does not match review target fact #%d", id, target))
			}
			if g.fields[id].Result != "" && g.fields[id].Result != "passed" {
				return proofError("review_stale", fmt.Sprintf("review fact #%d did not pass", id))
			}
			if id == verdictID {
				verified = true
			}
		} else if id == target {
			original = true
		}
	}
	if review != 0 && (!original || !verified) {
		return proofError("review_missing", fmt.Sprintf("cite the original fact #%d and the latest review verdict fact #%d", target, verdictID))
	}
	return g.checkAcceptance(goal, ids)
}

func (g *EvidenceGraph) Complete() bool {
	count := 0
	for id, n := range g.nodes {
		if n.Kind != NodeKindGoal {
			continue
		}
		c := conditions(n)
		if c.Acceptance.Confirm && !c.Confirmed {
			return false
		}
		if n.State != StateGoalMet || g.CheckProof(id, g.proofs[id]) != nil {
			return false
		}
		count++
	}
	return count > 0
}

func evidenceTx(ctx context.Context, tx *sql.Tx, exp int64) (*EvidenceGraph, error) {
	nodes, err := explorationNodes(ctx, tx, exp)
	if err != nil {
		return nil, err
	}
	edges, err := explorationEdges(ctx, tx, exp)
	if err != nil {
		return nil, err
	}
	return IndexEvidence(nodes, edges), nil
}

func (es *ExplorationStore) RecordWorkerFact(ctx context.Context, intent int64, owner string, payload map[string]any) (int64, error) {
	return es.recordWorkerFact(ctx, intent, owner, payload, "")
}

// RecordVerifiedDelivery binds the file read by bindDelivery to the bytes
// independently verified by the host. A concurrent replacement cannot become
// an observed delivery by changing the file after the receipt was sealed.
func (es *ExplorationStore) RecordVerifiedDelivery(ctx context.Context, intent int64, owner, name, evidence, digest string, receipt int64) (int64, error) {
	if digest == "" || name == "" {
		return 0, errors.New("missing verified file")
	}
	return es.recordWorkerFact(ctx, intent, owner, map[string]any{"delivery": name, "evidence": evidence, "confidence": "observed", "receipt_ids": []int64{receipt}}, digest)
}

func (es *ExplorationStore) recordWorkerFact(ctx context.Context, intent int64, owner string, payload map[string]any, digest string) (int64, error) {
	if err := es.bindReceipts(ctx, payload); err != nil {
		return 0, err
	}
	if err := es.bindDelivery(ctx, payload); err != nil {
		return 0, err
	}
	if digest != "" {
		receipts, _ := payload["receipts"].([]ExecutionReceipt)
		if payload["delivery_sha256"] != digest || len(receipts) != 1 || receipts[0].Digest != digest || receipts[0].Tool != "Write" || receipts[0].Target != payload["delivery"] {
			return 0, errors.New("verified file no longer matches the local receipt")
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	var id int64
	err = es.store.pool.QueryRowContext(ctx, `WITH fact AS (
  INSERT INTO public.exploration_nodes(exploration_id,kind,payload,priority,state,origin,revision,attempt_id)
  SELECT exploration_id,'fact',$4::jsonb,0,'confirmed',owner,revision,attempt_id FROM
   (SELECT exploration_id,owner,revision,attempt_id FROM public.exploration_nodes WHERE exploration_id=$1 AND id=$2 AND kind='intent'
    AND state='running' AND owner=$3 AND attempt_id=$5 AND attempt_id>0 AND revision=$6 FOR UPDATE) AS claimed RETURNING id
 ) INSERT INTO public.exploration_edges(exploration_id,src_id,rel,dst_id)
 SELECT $1,$2,'yields',id FROM fact RETURNING dst_id`, es.expID, intent, owner, string(jsonbClean(raw)), ExecutionAttempt(ctx), ExecutionRevision(ctx)).Scan(&id)
	return id, err
}

// Serialize review dispatch with other reviews, proof submission and final settlement.
func (es *ExplorationStore) addReview(ctx context.Context, raw []byte, priority int, origin string) (int64, error) {
	var spec EvidenceFields
	if err := json.Unmarshal(raw, &spec); err != nil {
		return 0, err
	}
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	if err = tx.QueryRowContext(ctx, `SELECT revision FROM public.explorations WHERE id=$1 AND status='open' AND ($2::bigint=0 OR revision=$2)
	  AND (deadline_unix=0 OR deadline_unix>extract(epoch FROM now())) FOR UPDATE`, es.expID, ExecutionRevision(ctx)).Scan(&id); err != nil {
		return 0, err
	}
	g, err := evidenceTx(ctx, tx, es.expID)
	if err != nil {
		return 0, err
	}
	if err := g.CheckReview(spec.ReviewGoal, spec.ReviewOf); err != nil {
		return 0, err
	}
	if g.nodes[spec.ReviewGoal].State == StateGoalMet {
		if _, err = tx.ExecContext(ctx, `UPDATE public.exploration_nodes SET state='open',payload=payload-'confirmed',completed_at=NULL,content_version=content_version+1,updated_at=now() WHERE exploration_id=$1 AND id=$2`, es.expID, spec.ReviewGoal); err != nil {
			return 0, err
		}
	}
	err = tx.QueryRowContext(ctx, `WITH review AS (
	  INSERT INTO public.exploration_nodes(exploration_id,kind,payload,priority,state,origin,revision)
	  VALUES ($1,'intent',$2::jsonb,$3,'open',$4,$6) RETURNING id
	) INSERT INTO public.exploration_edges(exploration_id,src_id,rel,dst_id)
	SELECT $1,$5,'spawns',id FROM review RETURNING dst_id`, es.expID, string(jsonbClean(raw)), priority, utf8Clean(origin), spec.ReviewGoal, id).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (es *ExplorationStore) ProveGoal(ctx context.Context, goal int64, ids []int64, summary string) error {
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var active int64
	if err = tx.QueryRowContext(ctx, `SELECT revision FROM public.explorations WHERE id=$1 AND status='open' AND ($2::bigint=0 OR revision=$2) FOR UPDATE`, es.expID, ExecutionRevision(ctx)).Scan(&active); err != nil {
		return err
	}
	graph, err := evidenceTx(ctx, tx, es.expID)
	if err != nil {
		return err
	}
	if conditions(graph.nodes[goal]).Pending {
		return errors.New("waiting for operator decision on this proof")
	}
	if conditions(graph.nodes[goal]).Rework {
		for _, id := range ids {
			if fact := graph.nodes[id]; fact == nil || !fact.CreatedAt.After(graph.nodes[goal].UpdatedAt) {
				return proofError("rework_required", "operator requested rework; submit fresh observations")
			}
		}
	}
	if err = graph.CheckProof(goal, ids); err != nil {
		return err
	}
	if err = graph.checkDeliveries(ctx, tx, es.expID, goal, ids, false); err != nil {
		return err
	}
	if _, err = graph.checkReports(ctx, tx, es.expID, goal, ids); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM public.exploration_edges WHERE exploration_id=$1 AND dst_id=$2 AND rel='proves'`, es.expID, goal); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO public.exploration_edges(exploration_id,src_id,rel,dst_id)
 SELECT $1,unnest($3::bigint[]),'proves',$2 ON CONFLICT DO NOTHING`, es.expID, goal, ids); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.exploration_nodes SET state=CASE WHEN $4 THEN 'open' ELSE 'met' END,payload=(payload-'confirmed'-'rework_requested')||jsonb_build_object('resolution',$3::text,'pending_confirmation',$4::boolean),
 content_version=content_version+1,updated_at=now(),completed_at=CASE WHEN $4 THEN NULL ELSE now() END WHERE exploration_id=$1 AND kind='goal' AND id=$2`, es.expID, goal, utf8Clean(summary), conditions(graph.nodes[goal]).Acceptance.Confirm); err != nil {
		return err
	}
	return tx.Commit()
}
