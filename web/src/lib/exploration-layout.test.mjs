import { CARD_HEIGHT, CARD_WIDTH, graphKind, graphLayout, graphSummary, graphView } from "./exploration-layout.ts";
import assert from "node:assert/strict";
import test from "node:test";

const node = (id, kind = "intent", state = "done") => ({ id, kind, state });
const edge = (src_id, rel, dst_id) => ({ src_id, rel, dst_id });

function assertSeparated(layout) {
  for (const [id, { x, y }] of layout) {
    assert(Number.isFinite(x) && Number.isFinite(y));
    for (const [other, pos] of layout) {
      if (other === id) continue;
      assert(Math.abs(pos.x - x) >= CARD_WIDTH || Math.abs(pos.y - y) >= CARD_HEIGHT, `overlap ${id} and ${other}`);
    }
  }
}

test("origin facts and payload variants are readable", () => {
  assert.equal(graphKind(node(1, "fact", "origin")), "begin");
  assert.equal(graphKind(node(2, "fact", "confirmed")), "fact");
  assert.equal(graphSummary({ payload: { summary: "  Verify ", detail: "notes" } }), "Verify");
  assert.equal(graphSummary({ payload: { body: "digest" } }), "digest");
  assert.equal(graphSummary({ payload: "legacy" }), "legacy");
  assert.equal(graphSummary({ payload: null }), "");
});

test("forks and joins progress left to right with room for unlinked hints", () => {
  const nodes = [node(1, "fact", "origin"), node(2, "goal"), node(3), node(4), node(5, "hint"), node(6, "fact")];
  const edges = [
    edge(1, "spawns", 3),
    edge(1, "spawns", 4),
    edge(3, "yields", 6),
    edge(6, "proves", 2),
    edge(4, "yields", 6),
  ];
  const positions = graphLayout(nodes, edges);
  assert.equal(positions.size, nodes.length);
  assertSeparated(positions);
  for (const e of edges) assert(positions.get(e.src_id).x < positions.get(e.dst_id).x);
  assert.equal(positions.get(3).x, positions.get(4).x);
  assert.deepEqual(
    positions,
    graphLayout(
      nodes.map((n) => ({ ...n, state: "running" })),
      edges,
    ),
  );
});

test("goal feedback loops remain visible and orphaned endpoints are ignored", () => {
  const graph = {
    nodes: [node(1, "goal"), node(2), node(3, "fact")],
    edges: [edge(1, "spawns", 2), edge(2, "yields", 3), edge(3, "proves", 1), edge(1, "spawns", 404)],
  };
  const { nodes, edges } = graphView(graph, false);
  assert.equal(edges.length, 3);
  const positions = graphLayout(nodes, edges);
  assertSeparated(positions);
  assert(positions.get(1).x < positions.get(3).x);
  assert.equal(graphLayout([], []).size, 0);
  assertSeparated(graphLayout(nodes, []));
});

test("active digests replace covered nodes, merge duplicate edges and expand without data loss", () => {
  const graph = {
    nodes: [
      node(1, "fact", "origin"),
      node(2),
      node(3),
      node(4, "fact"),
      node(5, "digest", "active"),
      node(6, "digest", "superseded"),
    ],
    edges: [
      edge(1, "spawns", 2),
      edge(1, "spawns", 3),
      edge(2, "spawns", 3),
      edge(2, "yields", 4),
      edge(4, "derived_from", 3),
      edge(5, "covers", 2),
      edge(5, "covers", 3),
    ],
  };
  const original = structuredClone(graph);
  const folded = graphView(graph, false);
  assert.equal(folded.canExpand, true);
  assert.deepEqual(
    folded.nodes.map((n) => n.id),
    [1, 4, 5],
  );
  assert.deepEqual(folded.edges, [edge(1, "spawns", 5), edge(5, "yields", 4)]);
  const expanded = graphView(graph, true);
  assert.deepEqual(expanded.nodes, original.nodes);
  assert.deepEqual(expanded.edges, original.edges);
  assert.deepEqual(graph, original);
});
