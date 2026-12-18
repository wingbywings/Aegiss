"use client";

import { type ReactNode, useEffect, useRef, useState } from "react";

import {
  Background,
  BaseEdge,
  type Edge,
  EdgeLabelRenderer,
  type EdgeProps,
  getBezierPath,
  Handle,
  MarkerType,
  type Node,
  type NodeProps,
  Panel,
  Position,
  ReactFlow,
  useReactFlow,
  useStore,
  useViewport,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import {
  ArrowRight,
  Box,
  CalendarDays,
  ChartColumn,
  ChevronLeft,
  ChevronRight,
  FileText,
  Focus,
  Globe,
  Maximize,
  Minimize,
  Minus,
  Plus,
  Quote,
  Server,
  Store,
  Users,
  X,
} from "lucide-react";

import { Button } from "@/components/ui/button";
import { type GraphRecord, knowledgeLayout } from "@/lib/knowledge-layout";
import { useLocale } from "@/lib/locale";
import { cn } from "@/lib/utils";

type Entity = { id: number; label: string };
type GraphNode = Node<
  {
    role: "subject" | "object" | "statement";
    item: GraphRecord;
    active: boolean;
    compact: boolean;
    open: () => void;
  },
  "memory"
>;
type GraphEdge = Edge<{ open: () => void; predicate: string; active: boolean }>;

function entityIcon(kind: string) {
  if (/store|shop|门店|店铺/i.test(kind)) return Store;
  if (/calendar|日历/i.test(kind)) return CalendarDays;
  if (/report|metric|报表|指标/i.test(kind)) return ChartColumn;
  if (/team|person|user|人员|团队|用户/i.test(kind)) return Users;
  if (/service|system|服务|系统/i.test(kind)) return Server;
  if (/domain|site|网站|领域/i.test(kind)) return Globe;
  if (/file|document|文档|文件/i.test(kind)) return FileText;
  return Box;
}

function MemoryNode({ data }: NodeProps<GraphNode>) {
  const zh = useLocale().locale === "zh";
  const { role, item, active, open, compact } = data;
  const linked = !!(item.object_id && item.object);
  const verticalSource = compact && (role === "object" || !linked);
  const verticalTarget = compact && role === "statement";
  const subject = role === "subject";
  const label = subject ? item.subject : item.object;
  const kind = subject ? item.kind : item.object_kind;
  const id = subject ? item.subject_id : item.object_id;
  const Icon = entityIcon(kind ?? "");
  return (
    <>
      {!subject && (
        <Handle
          type="target"
          position={verticalTarget ? Position.Top : Position.Left}
          style={verticalTarget && linked ? { left: "84%" } : undefined}
          className="opacity-0"
        />
      )}
      {role === "statement" ? (
        <button
          type="button"
          onClick={open}
          aria-pressed={active}
          title={item.body}
          className={cn(
            "nodrag pointer-events-auto h-full w-full cursor-pointer rounded-xl border border-emerald-200 bg-emerald-50 px-4 text-left transition-shadow hover:shadow-md dark:border-emerald-800 dark:bg-emerald-950",
            active && "border-2 border-emerald-500 ring-4 ring-emerald-500/15 dark:border-emerald-400",
          )}
        >
          <span className="mb-1 flex items-center gap-2 font-semibold text-emerald-700 text-sm dark:text-emerald-300">
            <Quote className="size-4 rotate-180 fill-current" />
            {zh ? "结论" : "Statement"}
          </span>
          <span className="wrap-anywhere line-clamp-2 font-medium text-[15px] leading-5">{item.body}</span>
        </button>
      ) : (
        <button
          type="button"
          onClick={open}
          disabled={!id}
          title={`${kind} · ${label} #${id} · ${zh ? "展开相邻关系" : "Explore neighbors"}`}
          className={cn(
            "nodrag pointer-events-auto relative grid size-full cursor-pointer place-items-center rounded-full border-2 border-blue-400 bg-blue-50 text-blue-600 transition-shadow hover:ring-6 hover:ring-blue-500/20 dark:bg-blue-950 dark:text-blue-300",
            subject && "border-blue-600 bg-blue-600 text-white dark:bg-blue-600 dark:text-white",
            active && "border-blue-600 ring-6 ring-blue-500/15 dark:border-blue-400",
          )}
        >
          <Icon className={subject ? "size-10" : "size-8"} />
          <span className="wrap-anywhere absolute top-full left-1/2 mt-2 line-clamp-2 w-36 -translate-x-1/2 font-semibold text-base text-foreground leading-5">
            {label}
          </span>
        </button>
      )}
      {role !== "statement" && (
        <Handle
          type="source"
          position={verticalSource ? Position.Bottom : Position.Right}
          style={verticalSource ? { bottom: -52 } : undefined}
          className="opacity-0"
        />
      )}
    </>
  );
}

function Relation({ data, markerEnd, style, ...props }: EdgeProps<GraphEdge>) {
  const [path, x, y] = getBezierPath(props);
  if (!data) return null;
  return (
    <>
      <BaseEdge path={path} markerEnd={markerEnd} style={style} />
      <EdgeLabelRenderer>
        <button
          type="button"
          title={data.predicate}
          aria-pressed={data.active}
          onClick={data.open}
          style={{ transform: `translate(-50%, -50%) translate(${x}px,${y}px)` }}
          className={cn(
            "nodrag nopan pointer-events-auto absolute max-w-36 cursor-pointer truncate rounded-full border border-violet-300 bg-violet-50 px-3 py-1 font-medium text-sm text-violet-700 hover:shadow-md dark:border-violet-700 dark:bg-violet-950 dark:text-violet-200",
            data.active && "border-violet-600 bg-violet-600 text-white dark:bg-violet-600 dark:text-white",
          )}
        >
          {data.predicate}
        </button>
      </EdgeLabelRenderer>
    </>
  );
}

const nodeTypes = { memory: MemoryNode };
const edgeTypes = { relation: Relation };

function ViewControls({
  height,
  center,
  layoutKey,
  graphWidth,
}: {
  height: number;
  center: number;
  layoutKey: string;
  graphWidth: number;
}) {
  const zh = useLocale().locale === "zh";
  const { zoomIn, zoomOut, setViewport, fitView } = useReactFlow();
  const width = useStore((s) => s.width);
  const available = useStore((s) => s.height);
  const { zoom } = useViewport();
  useEffect(() => {
    if (!width || !available || !layoutKey) return;
    // Keep text readable on dense pages. Fit view is available for an overview.
    const scale = Math.min(1.2, Math.max(0.76, (width - 24) / graphWidth));
    const visible = Math.min((available - 104) / scale, height);
    const mid = graphWidth < 600 ? center : Math.min(height - visible / 2, Math.max(visible / 2, center));
    void setViewport({ x: Math.max(4, (width - graphWidth * scale) / 2), y: available / 2 - mid * scale, zoom: scale });
  }, [layoutKey, center, height, width, available, setViewport, graphWidth]);
  return (
    <Panel position="bottom-left" className="flex items-center gap-1 rounded-lg border bg-card p-1 shadow-xs">
      <Button variant="ghost" size="icon-sm" aria-label={zh ? "缩小" : "Zoom out"} onClick={() => void zoomOut()}>
        <Minus />
      </Button>
      <span className="w-12 text-center text-xs tabular-nums">{Math.round(zoom * 100)}%</span>
      <Button variant="ghost" size="icon-sm" aria-label={zh ? "放大" : "Zoom in"} onClick={() => void zoomIn()}>
        <Plus />
      </Button>
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label={zh ? "适应画布" : "Fit view"}
        onClick={() => void fitView({ padding: { top: "62px", bottom: "88px", x: "6%" }, maxZoom: 1.2 })}
      >
        <Focus />
      </Button>
    </Panel>
  );
}

export type KnowledgeGraphProps<T> = {
  expanded: boolean;
  expand: (value: boolean) => void;
  items: T[];
  onExplore: (entity: Entity) => void;
  children: (item: T) => ReactNode;
};

export default function KnowledgeGraph<T extends GraphRecord>({
  items,
  onExplore,
  children,
  expanded,
  expand,
}: KnowledgeGraphProps<T>) {
  const zh = useLocale().locale === "zh";
  const [selected, select] = useState<number>();
  const [open, showDetails] = useState(true);
  const [jump, setJump] = useState<number>();

  const pane = useRef<HTMLDivElement>(null);
  const [compact, setCompact] = useState(false);
  useEffect(() => {
    if (!pane.current) return;
    const observer = new ResizeObserver(([entry]) => setCompact(entry.contentRect.width < 600));
    observer.observe(pane.current);
    return () => observer.disconnect();
  }, []);
  const { branches, entities, height, graphWidth, rowHeight } = knowledgeLayout(items, compact);
  const fullscreen = zh ? "全屏" : "Fullscreen";
  const exitFullscreen = zh ? "退出全屏" : "Exit fullscreen";
  const current = branches.find((b) => b.item.id === selected) ?? branches[0];
  const index = branches.indexOf(current);

  const nodes: GraphNode[] = [];
  const edges: GraphEdge[] = [];
  const layoutKey = branches.map((b) => b.item.id).join(",");
  const center = (compact ? current.y : (branches.find((b) => b.item.id === jump)?.y ?? 0)) + rowHeight / 2;

  useEffect(() => {
    if (!expanded) return;
    const handleEscape = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !document.querySelector('[role="dialog"]')) expand(false);
    };
    window.addEventListener("keydown", handleEscape);
    return () => window.removeEventListener("keydown", handleEscape);
  }, [expanded, expand]);

  for (const { item, y, hub, hubY, first } of branches) {
    const active = open && current.item.id === item.id;
    const inspect = () => {
      select(item.id);
      if (!open) setJump(item.id);
      showDetails(true);
    };
    const linked = !!(item.object_id && item.object);
    const subjectX = linked ? 44 : 156;
    if (first)
      nodes.push({
        id: hub,
        type: "memory",
        position: compact ? { x: subjectX, y: y + 12 } : { x: 36, y: hubY + 32 },
        width: compact ? 72 : 84,
        height: compact ? 72 : 84,
        data: {
          role: "subject",
          compact,
          item,
          active: open && current.hub === hub,
          open: () => item.subject_id && onExplore({ id: item.subject_id, label: item.subject }),
        },
      });
    const statement = `statement-${item.id}`;
    const object = `object-${item.id}`;
    if (linked) {
      nodes.push({
        id: object,
        type: "memory",
        position: compact ? { x: 268, y: y + 12 } : { x: 336, y: y + 38 },
        width: 72,
        height: 72,
        data: {
          role: "object",
          compact,
          item,
          active,
          open: () => item.object_id && onExplore({ id: item.object_id, label: item.object ?? "" }),
        },
      });
      edges.push({
        id: `result-${item.id}`,
        source: object,
        target: statement,
        type: "straight",
        data: { predicate: item.predicate, active, open: inspect },
        style: { stroke: active ? "#059669" : "#34b896", strokeWidth: active ? 2.6 : 1.8, strokeDasharray: "7 5" },
      });
    }
    const targetX = linked ? 518 : 336;
    nodes.push({
      id: statement,
      type: "memory",
      position: compact ? { x: 28, y: y + 192 } : { x: targetX, y: y + 29 },
      width: compact ? 328 : 764 - targetX,
      height: 90,
      data: { role: "statement", item, active, compact, open: inspect },
    });
    const color = active ? "#7c3aed" : "#b197f6";
    edges.push({
      id: `relation-${item.id}`,
      source: hub,
      target: linked ? object : statement,
      type: "relation",
      markerEnd: { type: MarkerType.ArrowClosed, color, width: 10, height: 10 },
      style: { stroke: color, strokeWidth: active ? 3 : 2 },
      data: { predicate: item.predicate, active, open: inspect },
    });
  }
  const move = (step: number) => {
    const next = branches[index + step];
    select(next.item.id);
    setJump(next.item.id);
  };

  return (
    <div
      className={cn(
        "@container overflow-hidden rounded-xl border bg-card",
        expanded && "fixed inset-0 z-40 rounded-none",
      )}
    >
      <div
        className={cn(
          "flex min-h-[480px] @min-[880px]:flex-row flex-col",
          expanded ? "h-dvh overflow-auto" : "@min-[880px]:h-[calc(100dvh-11rem)]",
        )}
      >
        <div ref={pane} className="relative min-h-[460px] min-w-0 flex-1">
          <div className="absolute inset-0">
            <ReactFlow<GraphNode, GraphEdge>
              key={graphWidth}
              nodes={nodes}
              edges={edges}
              nodeTypes={nodeTypes}
              edgeTypes={edgeTypes}
              onEdgeClick={(_, edge) => edge.data?.open()}
              minZoom={0.015}
              maxZoom={2.5}
              nodesDraggable={false}
              nodesConnectable={false}
              nodesFocusable={false}
              edgesFocusable={false}
              elementsSelectable={false}
              deleteKeyCode={null}
              proOptions={{ hideAttribution: true }}
            >
              <Background gap={18} size={1} color="color-mix(in srgb, var(--muted-foreground) 30%, transparent)" />
              <Panel position="top-left" className="flex items-center gap-3 rounded-lg bg-card/95 px-2 py-1.5 text-xs">
                <span className="flex items-center gap-1.5">
                  <span className="size-3.5 rounded-full border border-blue-500 bg-blue-100" />
                  {zh ? "实体" : "Entity"}
                </span>
                <span className="flex items-center gap-1.5">
                  <ArrowRight className="size-4 text-violet-500" />
                  {zh ? "关系" : "Relation"}
                </span>
                <span className="flex items-center gap-1.5">
                  <span className="h-3 w-5 rounded-sm border border-emerald-500 bg-emerald-100" />
                  {zh ? "结论" : "Statement"}
                </span>
              </Panel>
              <Panel position="top-right">
                <Button
                  variant="outline"
                  size="icon"
                  aria-label={expanded ? exitFullscreen : fullscreen}
                  onClick={() => expand(!expanded)}
                >
                  {expanded ? <Minimize /> : <Maximize />}
                </Button>
              </Panel>
              <ViewControls graphWidth={graphWidth} height={height} center={center} layoutKey={layoutKey} />
              <Panel
                position="bottom-right"
                className="@min-[540px]:block hidden rounded-lg bg-card/95 px-2 py-1 text-muted-foreground text-xs"
              >
                {zh
                  ? `${entities} 个实体 · ${items.length} 条关系 · ${items.length} 条结论`
                  : `${entities} entities · ${items.length} relations · ${items.length} statements`}
              </Panel>
            </ReactFlow>
          </div>
        </div>
        {open && (
          <aside className="flex min-h-0 @min-[880px]:w-[27%] @min-[880px]:min-w-64 shrink-0 flex-col border-t @min-[880px]:border-t-0 @min-[880px]:border-l">
            <div className="flex items-center gap-1 border-b px-4 py-3">
              <h2 className="mr-auto font-semibold text-base">{zh ? "记忆详情" : "Memory details"}</h2>
              <Button
                size="icon-xs"
                variant="ghost"
                disabled={index === 0}
                aria-label={zh ? "上一条" : "Previous memory"}
                onClick={() => move(-1)}
              >
                <ChevronLeft />
              </Button>
              <span className="text-muted-foreground text-xs tabular-nums">
                {index + 1}/{items.length}
              </span>
              <Button
                size="icon-xs"
                variant="ghost"
                disabled={index === items.length - 1}
                aria-label={zh ? "下一条" : "Next memory"}
                onClick={() => move(1)}
              >
                <ChevronRight />
              </Button>
              <Button
                size="icon-xs"
                variant="ghost"
                aria-label={zh ? "关闭详情" : "Close details"}
                onClick={() => showDetails(false)}
              >
                <X />
              </Button>
            </div>
            <div key={current.item.id} className="wrap-anywhere min-h-0 space-y-4 overflow-y-auto p-4">
              {children(current.item)}
            </div>
          </aside>
        )}
      </div>
    </div>
  );
}
