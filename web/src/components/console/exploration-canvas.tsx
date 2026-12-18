"use client";

import { type RefObject, useEffect, useMemo, useRef, useState } from "react";

import {
  Background,
  BaseEdge,
  type Edge,
  type EdgeProps,
  getBezierPath,
  Handle,
  MarkerType,
  MiniMap,
  type Node,
  type NodeProps,
  Panel,
  Position,
  ReactFlow,
  useReactFlow,
  useStore,
  useViewport,
  type XYPosition,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { ArrowRight, FoldHorizontal, Maximize, Minus, Plus, RotateCcw, UnfoldHorizontal } from "lucide-react";

import { Button } from "@/components/ui/button";
import { taskAgentLabel } from "@/lib/console-i18n";
import {
  CARD_HEIGHT,
  CARD_WIDTH,
  COLUMN_STEP,
  graphKind,
  graphLayout,
  graphSummary,
  graphView,
} from "@/lib/exploration-layout";
import { useLocale } from "@/lib/locale";
import type { ExplorationGraph, ExplorationNode } from "@/lib/runtime-api";
import { cn } from "@/lib/utils";

import { GraphState, KindIcon, kindMeta, relationMeta } from "./exploration-labels";

type FlowNode = Node<{ node: ExplorationNode; muted: boolean }, "exploration">;

function NodeCard({ data, dragging }: NodeProps<FlowNode>) {
  const { locale } = useLocale();
  const { node, muted } = data;
  const kind = graphKind(node);
  const meta = kindMeta(kind);
  const summary = graphSummary(node);
  return (
    <>
      <Handle type="target" position={Position.Left} className="opacity-0" />
      <button
        type="button"
        title={summary}
        className={cn(
          "flex size-full cursor-pointer flex-col justify-between rounded-2xl border bg-card p-3 text-left text-card-foreground shadow-[0_2px_5px_#0f172a0a,0_6px_16px_#0f172a05] transition hover:border-blue-400 hover:shadow-md focus-visible:outline-2 focus-visible:outline-blue-500",
          node.state === "running" && "border-blue-400 ring-3 ring-blue-500/10",
          dragging && "cursor-grabbing shadow-lg",
          muted && "opacity-25 hover:opacity-100 focus-visible:opacity-100",
        )}
      >
        <span className="flex w-full items-center gap-2">
          <KindIcon kind={kind} />
          <span className="truncate font-semibold text-sm">{meta[locale]}</span>
          <span className="ml-auto font-mono text-muted-foreground text-xs">#{node.id}</span>
        </span>
        <span className="wrap-anywhere line-clamp-2 w-full text-sm leading-5">{summary || meta[locale]}</span>
        <span className="flex w-full items-center gap-2">
          <GraphState state={node.state} locale={locale} />
          {node.owner && (
            <span className="ml-auto truncate text-muted-foreground text-xs">{taskAgentLabel(locale, node.owner)}</span>
          )}
          {node.priority > 0 && (
            <span className="rounded bg-muted px-1.5 font-medium text-[11px] text-muted-foreground">
              P{node.priority}
            </span>
          )}
        </span>
      </button>
      <Handle type="source" position={Position.Right} className="opacity-0" />
    </>
  );
}

// A proof can lead back to the goal that spawned the work. Route feedback
// and cross-column links around the cards, keeping the arrow in API direction.
function RelationEdge(props: EdgeProps<Edge<{ lane: number }>>) {
  const { sourceX: x, sourceY: y, targetX: tx, targetY: ty, data, label, style, markerEnd } = props;
  let [path, labelX, labelY] = getBezierPath(props);
  if (data && (tx <= x || tx - x > COLUMN_STEP)) {
    const lane = Math.min(data.lane, y - CARD_HEIGHT / 2 - 32, ty - CARD_HEIGHT / 2 - 32);
    const dir = tx <= x ? -1 : 1;
    path = `M ${x} ${y} q 24 0 24 -24 V ${lane + 12} q 0 -12 ${12 * dir} -12 H ${tx - 24 - 12 * dir} q ${12 * dir} 0 ${12 * dir} 12 V ${ty - 24} q 0 24 24 24`;
    labelX = (x + tx) / 2;
    labelY = lane;
  }
  return (
    <BaseEdge
      path={path}
      style={style}
      markerEnd={markerEnd}
      label={label}
      labelX={labelX}
      labelY={labelY}
      labelStyle={{ fill: "var(--foreground)", fontSize: 12, fontWeight: 500 }}
      labelBgStyle={{ fill: "var(--card)", stroke: style?.stroke, strokeOpacity: 0.45 }}
      labelBgPadding={[7, 4]}
      labelBgBorderRadius={7}
    />
  );
}

const nodeTypes = { exploration: NodeCard };
const edgeTypes = { relation: RelationEdge };
const fitOptions = { padding: { x: "5%", top: "66px", bottom: "78px" }, maxZoom: 1.1 } as const;

function ViewControls({
  onReset,
  layoutKey,
  manual,
}: {
  manual: RefObject<boolean>;
  onReset: () => void;
  layoutKey: string;
}) {
  const { locale } = useLocale();
  const { zoomIn, zoomOut, fitView, getNodes, setViewport } = useReactFlow<FlowNode>();
  const width = useStore((s) => s.width);
  const height = useStore((s) => s.height);
  const { zoom } = useViewport();
  const zh = locale === "zh";
  const fit = zh ? "适应画布" : "Fit view";
  const reset = zh ? "重置布局" : "Reset layout";

  useEffect(() => {
    if (!width || !height || !layoutKey || manual.current) return;
    const frame = requestAnimationFrame(() => {
      const visible = getNodes().filter((n) => !n.data.muted);
      const start = visible.find((n) => graphKind(n.data.node) === "begin") ?? visible[0];
      if (!start) return;
      // On phones show a legible starting point. Fit view still offers the full overview.
      if (width < 580 && visible.length > 1) {
        const scale = Math.min(0.9, width / 440);
        void setViewport({
          x: 22 - start.position.x * scale,
          y: height / 2 - (start.position.y + CARD_HEIGHT / 2) * scale - 20,
          zoom: scale,
        });
      } else {
        void fitView({ ...fitOptions, nodes: visible });
      }
    });
    return () => cancelAnimationFrame(frame);
  }, [layoutKey, width, height, getNodes, fitView, setViewport, manual]);
  return (
    <>
      <Panel position="bottom-left" className="flex items-center gap-0.5 rounded-xl border bg-card p-1 shadow-sm">
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={zh ? "缩小" : "Zoom out"}
          onClick={() => {
            manual.current = true;
            void zoomOut();
          }}
        >
          <Minus />
        </Button>
        <span className="w-12 text-center text-muted-foreground text-xs tabular-nums">{Math.round(zoom * 100)}%</span>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={zh ? "放大" : "Zoom in"}
          onClick={() => {
            manual.current = true;
            void zoomIn();
          }}
        >
          <Plus />
        </Button>
        <span className="mx-1 h-4 w-px bg-border" />
        <Button
          variant="ghost"
          size="icon-sm"
          title={fit}
          aria-label={fit}
          onClick={() => {
            manual.current = false;
            void fitView(fitOptions);
          }}
        >
          <Maximize />
        </Button>
        <Button variant="ghost" size="icon-sm" title={reset} aria-label={reset} onClick={onReset}>
          <RotateCcw />
        </Button>
      </Panel>
      <MiniMap<FlowNode>
        pannable
        zoomable
        nodeStrokeWidth={0}
        nodeBorderRadius={8}
        ariaLabel={zh ? "探索图缩略图" : "Graph minimap"}
        style={{
          width: width < 580 ? 92 : 148,
          height: width < 580 ? 58 : 94,
          backgroundColor: "var(--card)",
        }}
        className="overflow-hidden rounded-xl border shadow-sm max-[350px]:hidden"
        maskColor="rgb(148 163 184 / 0.2)"
        nodeColor={(n) => kindMeta(graphKind(n.data.node)).color}
      />
    </>
  );
}

export default function ExplorationCanvas({
  graph,
  onInspect,
}: {
  graph: ExplorationGraph;
  onInspect: (id: number) => void;
}) {
  const { locale } = useLocale();
  const zh = locale === "zh";
  const manual = useRef(false);
  const [expanded, setExpanded] = useState(false);
  const [focus, setFocus] = useState("");
  const [manualPositions, setManualPositions] = useState(new Map<string, XYPosition>());
  const [resetId, setResetId] = useState(0);
  const view = useMemo(() => graphView(graph, expanded), [graph, expanded]);
  const layout = useMemo(() => graphLayout(view.nodes, view.edges), [view]);
  const counts = new Map<string, number>();
  const running = new Set<number>();
  let lane = -44;
  for (const node of view.nodes) {
    const kind = graphKind(node);
    counts.set(kind, (counts.get(kind) ?? 0) + 1);
    if (node.state === "running") running.add(node.id);
    lane = Math.min(lane, (layout.get(node.id)?.y ?? 0) - 44);
  }
  const filter = counts.has(focus) ? focus : "";
  const all = zh ? "全部节点" : "All nodes";
  const fold = zh ? "折叠摘要" : "Fold digests";
  const expand = zh ? "展开摘要" : "Expand digests";
  const nodes: FlowNode[] = view.nodes.map((node) => ({
    id: String(node.id),
    type: "exploration",
    position: manualPositions.get(String(node.id)) ?? layout.get(node.id) ?? { x: 0, y: 0 },
    width: CARD_WIDTH,
    height: CARD_HEIGHT,
    measured: { width: CARD_WIDTH, height: CARD_HEIGHT },
    data: { node, muted: !!filter && graphKind(node) !== filter },
  }));
  const edges: Edge[] = view.edges.map((edge) => {
    const meta = relationMeta(edge.rel);
    return {
      id: `${edge.src_id}-${edge.rel}-${edge.dst_id}`,
      type: "relation",
      source: String(edge.src_id),
      target: String(edge.dst_id),
      data: { lane },
      label: meta[locale],
      animated: running.has(edge.dst_id),
      style: { stroke: meta.color, strokeWidth: 2 },
      markerEnd: { type: MarkerType.ArrowClosed, color: meta.color, width: 15, height: 15 },
    };
  });
  function reset() {
    manual.current = false;
    setManualPositions(new Map());
    setResetId((id) => id + 1);
  }
  return (
    <div className="overflow-hidden rounded-xl border bg-card">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b px-3 py-2.5 text-xs">
        <div className="flex min-w-0 items-center gap-1 overflow-x-auto sm:flex-wrap">
          {[["", nodes.length] as const, ...counts].map(([kind, count]) => (
            <button
              key={kind}
              type="button"
              aria-pressed={filter === kind}
              onClick={() => {
                manual.current = false;
                setFocus(filter === kind ? "" : kind);
              }}
              className="inline-flex h-8 shrink-0 cursor-pointer items-center gap-1.5 rounded-lg px-2 font-medium transition-colors hover:bg-muted aria-pressed:bg-muted aria-pressed:shadow-xs"
            >
              {kind && <KindIcon kind={kind} small />}
              {kind ? kindMeta(kind)[locale] : all}
              <span className="text-muted-foreground tabular-nums">{count}</span>
            </button>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-3 text-muted-foreground">
          {Array.from(new Set(view.edges.map((e) => e.rel))).map((rel) => {
            const meta = relationMeta(rel);
            return (
              <span key={rel} className="inline-flex items-center gap-1">
                <ArrowRight className="size-4" style={{ color: meta.color }} />
                {meta[locale]}
              </span>
            );
          })}
          {view.canExpand && (
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                setExpanded(!expanded);
                reset();
              }}
            >
              {expanded ? <FoldHorizontal /> : <UnfoldHorizontal />}
              {expanded ? fold : expand}
            </Button>
          )}
        </div>
      </div>
      <div className="h-[clamp(360px,calc(100dvh-335px),640px)] bg-slate-50 md:h-[clamp(380px,calc(100dvh-230px),1000px)] dark:bg-neutral-950">
        {nodes.length === 0 ? (
          <p className="grid h-full place-items-center text-muted-foreground text-sm">
            {zh ? "暂无探索节点" : "No exploration nodes yet"}
          </p>
        ) : (
          <ReactFlow<FlowNode>
            key={resetId}
            nodes={nodes}
            edges={edges}
            nodeTypes={nodeTypes}
            edgeTypes={edgeTypes}
            onMoveStart={(event) => {
              if (event) manual.current = true;
            }}
            onNodeDragStart={() => {
              manual.current = true;
            }}
            onNodesChange={(changes) => {
              const moved = changes.filter((change) => change.type === "position");
              if (!moved.length) return;
              setManualPositions((prev) => {
                const next = new Map(prev);
                for (const change of moved) if (change.position) next.set(change.id, change.position);
                return next;
              });
            }}
            onNodeClick={(_, n) => onInspect(n.data.node.id)}
            minZoom={0.05}
            maxZoom={2}
            nodesConnectable={false}
            nodesFocusable={false}
            edgesFocusable={false}
            elementsSelectable={false}
            deleteKeyCode={null}
            onlyRenderVisibleElements
            proOptions={{ hideAttribution: true }}
          >
            <Background gap={19} size={1} color="color-mix(in srgb, var(--muted-foreground) 32%, transparent)" />
            <ViewControls
              manual={manual}
              onReset={reset}
              layoutKey={`${filter}/${nodes.map((n) => n.id).join(",")}/${edges.map((e) => e.id).join(",")}`}
            />
          </ReactFlow>
        )}
      </div>
    </div>
  );
}
