import type { ExplorationEdge, ExplorationGraph, ExplorationNode } from "./runtime-api";

export const CARD_WIDTH = 236;
export const CARD_HEIGHT = 128;
export const COLUMN_STEP = CARD_WIDTH + 98;
const ROW_STEP = CARD_HEIGHT + 48;

export function graphKind(node: ExplorationNode) {
  return node.kind === "fact" && node.state === "origin" ? "begin" : node.kind;
}

export function graphSummary({ payload }: ExplorationNode) {
  if (typeof payload === "string") return payload;
  if (!payload || typeof payload !== "object") return "";
  for (const field of ["summary", "name", "text", "body", "description", "detail"]) {
    const value = (payload as Record<string, unknown>)[field];
    if (typeof value === "string" && value.trim()) return value.trim();
  }
  return "";
}

// Keep the original graph for the inspector. Only the canvas contracts covered nodes.
export function graphView(graph: ExplorationGraph, expanded: boolean) {
  const byId = new Map(graph.nodes.map((n) => [n.id, n]));
  const covered = new Map<number, number>();
  for (const edge of graph.edges) {
    const digest = byId.get(edge.src_id);
    if (edge.rel === "covers" && digest?.kind === "digest" && digest.state === "active") {
      covered.set(edge.dst_id, digest.id);
    }
  }
  const nodes = expanded
    ? graph.nodes
    : graph.nodes.filter((n) => !covered.has(n.id) && !(n.kind === "digest" && n.state === "superseded"));
  const ids = new Set(nodes.map((n) => n.id));
  const resolve = (id: number) => (expanded ? id : (covered.get(id) ?? id));
  const unique = new Map<string, ExplorationEdge>();
  for (const edge of graph.edges) {
    const src = resolve(edge.src_id);
    const dst = resolve(edge.dst_id);
    if (src === dst || !ids.has(src) || !ids.has(dst)) continue;
    unique.set(`${src}:${edge.rel}:${dst}`, { ...edge, src_id: src, dst_id: dst });
  }
  const edges = Array.from(unique.values()).filter(
    (e) => expanded || e.rel !== "derived_from" || !unique.has(`${e.dst_id}:yields:${e.src_id}`),
  );
  return { nodes, edges, canExpand: covered.size > 0 || graph.nodes.some((n) => n.state === "superseded") };
}

// ARTEX's left-to-right layout. Reverse DFS finish order places feedback edges
// behind their targets without removing these relationships from the drawing.
export function graphLayout(nodes: ExplorationNode[], edges: ExplorationEdge[]) {
  const ids = nodes.map((n) => n.id);
  const out = new Map(ids.map((id) => [id, [] as number[]]));
  const neighbors = new Map(ids.map((id) => [id, [] as number[]]));
  for (const { src_id: from, dst_id: to } of edges) {
    out.get(from)?.push(to);
    neighbors.get(from)?.push(to);
    neighbors.get(to)?.push(from);
  }
  const visited = new Set<number>();
  const order: number[] = [];
  for (const root of ids) {
    if (visited.has(root)) continue;
    const stack = [{ id: root, index: 0 }];
    visited.add(root);
    while (stack.length) {
      const top = stack[stack.length - 1];
      const next = out.get(top.id)?.[top.index++];
      if (next === undefined) {
        order.push(top.id);
        stack.pop();
      } else if (!visited.has(next)) {
        visited.add(next);
        stack.push({ id: next, index: 0 });
      }
    }
  }
  const depth = new Map<number, number>();
  const finished = new Set<number>();
  for (const id of order.reverse()) {
    finished.add(id);
    for (const child of out.get(id) ?? []) {
      if (!finished.has(child)) depth.set(child, Math.max(depth.get(child) ?? 0, (depth.get(id) ?? 0) + 1));
    }
  }

  const columns: number[][] = [];
  const isolated: number[] = [];
  for (const id of ids) {
    if (!neighbors.get(id)?.length) isolated.push(id);
    else {
      const col = depth.get(id) ?? 0;
      columns[col] ??= [];
      columns[col].push(id);
    }
  }
  // Order siblings by their neighbors in the adjacent column to reduce crossings.
  function sweep(direction: 1 | -1) {
    for (let c = direction === 1 ? 1 : columns.length - 2; c >= 0 && c < columns.length; c += direction) {
      const ranks = new Map(columns[c - direction].map((id, i) => [id, i]));
      const scores = new Map(
        columns[c].map((id, i) => {
          const linked = (neighbors.get(id) ?? []).flatMap((other) => ranks.get(other) ?? []);
          return [id, linked.length ? linked.reduce((sum, rank) => sum + rank, 0) / linked.length : i];
        }),
      );
      columns[c].sort((a, b) => (scores.get(a) ?? 0) - (scores.get(b) ?? 0));
    }
  }
  for (let i = 0; i < 3; i++) {
    sweep(1);
    sweep(-1);
  }
  const positions = new Map<number, { x: number; y: number }>();
  let rows = 0;
  columns.forEach((column, c) => {
    rows = Math.max(rows, column.length);
    column.forEach((id, i) => {
      positions.set(id, { x: c * COLUMN_STEP, y: (i - (column.length - 1) / 2) * ROW_STEP });
    });
  });
  // Pending goals and hints may have no links. Keep them visible without inventing edges.
  const width = Math.max(columns.length, Math.ceil(Math.sqrt(isolated.length)));
  isolated.forEach((id, i) => {
    positions.set(id, {
      x: (i % width) * COLUMN_STEP,
      y: (Math.floor(i / width) + (rows ? (rows + 1) / 2 : 0)) * ROW_STEP,
    });
  });
  return positions;
}
