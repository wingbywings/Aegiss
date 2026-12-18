"use client";

import { useState } from "react";

import dynamic from "next/dynamic";

import { ArrowLeft, ArrowRight, MessagesSquare } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { consoleCopy, constraintModeLabel, taskAgentLabel } from "@/lib/console-i18n";
import { graphKind, graphSummary } from "@/lib/exploration-layout";
import { useLocale } from "@/lib/locale";
import {
  type ExplorationGraph,
  type ExplorationNode,
  killExplorationIntent,
  pauseExplorationIntent,
  rerunBlockedExplorationIntents,
  rerunExplorationIntent,
  resumeExplorationIntent,
  steerExplorationIntent,
} from "@/lib/runtime-api";

import { GraphState, KindIcon, kindMeta, relationMeta } from "./exploration-labels";

const ExplorationCanvas = dynamic(() => import("./exploration-canvas"), {
  ssr: false,
  loading: () => <div className="h-[60vh] animate-pulse rounded-xl border bg-muted/50" />,
});

export function ExplorationGraphView({
  explorationId,
  graph,
  readOnly = false,
  onSelect,
  onReload,
}: {
  explorationId: number;
  graph: ExplorationGraph | null;
  readOnly?: boolean;
  onSelect?: (nodeId: number) => void;
  onReload: () => Promise<void>;
}) {
  const { locale } = useLocale();
  const zh = locale === "zh";
  const copy = consoleCopy[locale].tasks;
  const [selected, setSelected] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  if (!graph) {
    return <p className="py-6 text-muted-foreground text-sm">{consoleCopy[locale].loading}</p>;
  }

  async function retryBlocked() {
    setBusy(true);
    setErr("");
    try {
      await rerunBlockedExplorationIntents(explorationId);
      await onReload();
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  const incomingLabel = zh ? "入边" : "Incoming";
  const outgoingLabel = zh ? "出边" : "Outgoing";
  const hasBlocked = !readOnly && graph.nodes.some((n) => n.kind === "intent" && n.state === "blocked");
  const byId = new Map(graph.nodes.map((n) => [n.id, n]));
  const node = selected === null ? undefined : byId.get(selected);
  const links = node ? graph.edges.filter((e) => e.src_id === node.id || e.dst_id === node.id) : [];
  return (
    <div className="min-w-0 space-y-3">
      {err && (
        <p role="alert" className="rounded-md bg-destructive/10 px-3 py-2 text-destructive text-xs">
          {err}
        </p>
      )}
      {(graph.constraints.length > 0 || hasBlocked) && (
        <div className="flex flex-wrap items-center gap-2">
          {graph.constraints.length > 0 && (
            <h3 className="font-medium text-muted-foreground text-xs">{copy.constraintsTitle}</h3>
          )}
          {graph.constraints.map((c) => (
            <Badge
              key={c.id}
              className="wrap-anywhere h-auto max-w-full shrink whitespace-normal"
              variant={c.mode === "deny" ? "destructive" : "secondary"}
            >
              {constraintModeLabel(locale, c.mode)} · {c.rule}
            </Badge>
          ))}
          {hasBlocked && (
            <Button className="ml-auto" size="sm" variant="outline" disabled={busy} onClick={() => void retryBlocked()}>
              {copy.rerunBlockedBtn}
            </Button>
          )}
        </div>
      )}
      <ExplorationCanvas key={explorationId} graph={graph} onInspect={setSelected} />
      <Sheet
        open={!!node}
        onOpenChange={(open) => {
          if (!open) setSelected(null);
        }}
      >
        <SheetContent className="gap-0 data-[side=right]:w-full data-[side=right]:sm:max-w-md">
          {node && (
            <>
              <SheetHeader className="gap-2 border-b px-5 py-4">
                <SheetTitle className="flex items-center gap-2 pr-8">
                  <KindIcon kind={graphKind(node)} />
                  {kindMeta(graphKind(node))[locale]}
                  <span className="font-mono text-muted-foreground text-sm">#{node.id}</span>
                  <GraphState state={node.state} locale={locale} />
                </SheetTitle>
                <SheetDescription className="text-xs">
                  v{node.content_version} · {new Date(node.updated_at).toLocaleString(zh ? "zh-CN" : "en-US")}
                </SheetDescription>
              </SheetHeader>
              <div key={node.id} className="min-h-0 flex-1 space-y-5 overflow-y-auto p-5 text-sm">
                <div className="space-y-3">
                  <p className="wrap-anywhere whitespace-pre-wrap leading-relaxed">{graphSummary(node)}</p>
                  <div className="flex flex-wrap gap-2 text-muted-foreground text-xs">
                    {node.origin && (
                      <span className="wrap-anywhere">
                        {zh ? "来源" : "Origin"} · {node.origin}
                      </span>
                    )}
                    {node.owner && <span className="wrap-anywhere">{taskAgentLabel(locale, node.owner)}</span>}
                    {node.priority > 0 && (
                      <span>
                        {zh ? "优先级" : "Priority"} · P{node.priority}
                      </span>
                    )}
                  </div>
                  {node.blocked_reason && <p className="wrap-anywhere text-destructive">{node.blocked_reason}</p>}
                  {node.kind === "intent" && onSelect && (
                    <Button size="sm" variant="outline" onClick={() => onSelect(node.id)}>
                      <MessagesSquare />
                      {zh ? "打开会话" : "Open session"}
                    </Button>
                  )}
                  {!readOnly && node.kind === "intent" && (
                    <IntentControls node={node} explorationId={explorationId} onReload={onReload} />
                  )}
                </div>
                {links.length > 0 && (
                  <section className="space-y-2 border-t pt-4">
                    <h3 className="font-medium text-muted-foreground text-xs">
                      {zh ? "关联节点" : "Connected nodes"} · {links.length}
                    </h3>
                    {links.map((e) => {
                      const outgoing = e.src_id === node.id;
                      const otherId = outgoing ? e.dst_id : e.src_id;
                      const other = byId.get(otherId);
                      const relation = relationMeta(e.rel);
                      const Arrow = outgoing ? ArrowRight : ArrowLeft;
                      return (
                        <button
                          key={`${e.src_id}-${e.rel}-${e.dst_id}`}
                          type="button"
                          disabled={!other}
                          onClick={() => setSelected(otherId)}
                          className="flex w-full items-center gap-3 rounded-lg border px-3 py-2 text-left hover:bg-muted disabled:opacity-50"
                        >
                          {other && <KindIcon kind={graphKind(other)} small />}
                          <span className="min-w-0 flex-1">
                            <span className="flex items-center gap-1.5 text-muted-foreground text-xs">
                              <Arrow
                                className="size-4"
                                style={{ color: relation.color }}
                                aria-label={outgoing ? outgoingLabel : incomingLabel}
                              />
                              {relation[locale]} · {other && kindMeta(graphKind(other))[locale]} #{otherId}
                            </span>
                            {other && <span className="wrap-anywhere mt-1 line-clamp-2">{graphSummary(other)}</span>}
                          </span>
                        </button>
                      );
                    })}
                  </section>
                )}
                <details className="border-t pt-4">
                  <summary className="cursor-pointer font-medium text-muted-foreground text-xs">
                    {zh ? "节点数据" : "Node data"}
                  </summary>
                  <pre className="wrap-anywhere mt-3 whitespace-pre-wrap rounded-lg bg-muted/60 p-3 font-mono text-xs">
                    {JSON.stringify(node, null, 2)}
                  </pre>
                </details>
              </div>
            </>
          )}
        </SheetContent>
      </Sheet>
    </div>
  );
}

export function IntentControls({
  node,
  explorationId,
  onReload,
}: {
  node: ExplorationNode;
  explorationId: number;
  onReload: () => Promise<void>;
}) {
  const { locale } = useLocale();
  const copy = consoleCopy[locale].tasks;
  const [message, setMessage] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [sent, setSent] = useState(false);
  const id = node.id;
  async function run(fn: () => Promise<unknown>) {
    if (busy) return;
    setBusy(true);
    setErr("");
    setSent(false);
    try {
      await fn();
      await onReload();
    } catch (e) {
      setErr(String(e));
    } finally {
      setBusy(false);
    }
  }
  const running = node.state === "running";
  return (
    <div className="flex flex-wrap items-center gap-2">
      {running && (
        <form
          className="flex min-w-40 flex-1 items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            if (message.trim())
              void run(async () => {
                await steerExplorationIntent(explorationId, id, message.trim());
                setMessage("");
                setSent(true);
              });
          }}
        >
          <Input
            className="h-8 text-xs"
            placeholder={copy.steerPlaceholder}
            value={message}
            onChange={(e) => setMessage(e.target.value)}
          />
          <Button size="sm" type="submit" variant="secondary" disabled={busy || !message.trim()}>
            {locale === "zh" ? "纠偏" : "Steer"}
          </Button>
        </form>
      )}
      {(running || node.state === "open") && (
        <Button
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={() => void run(() => pauseExplorationIntent(explorationId, id))}
        >
          {copy.pauseIntentBtn}
        </Button>
      )}
      {running && (
        <Button
          size="sm"
          variant="destructive"
          disabled={busy}
          onClick={() => {
            if (window.confirm(`${copy.killBtn} #${id}?`)) void run(() => killExplorationIntent(explorationId, id));
          }}
        >
          {copy.killBtn}
        </Button>
      )}
      {node.state === "paused" && (
        <Button
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={() => void run(() => resumeExplorationIntent(explorationId, id))}
        >
          {copy.resumeIntentBtn}
        </Button>
      )}
      {["exhausted", "blocked", "stopped"].includes(node.state) && (
        <Button
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={() => void run(() => rerunExplorationIntent(explorationId, id))}
        >
          {copy.rerunIntentBtn}
        </Button>
      )}
      {sent && running && (
        <p className="text-muted-foreground text-xs">{locale === "zh" ? "纠偏指令已排队" : "Guidance queued"}</p>
      )}
      {err && (
        <p role="alert" className="text-destructive text-xs">
          {err}
        </p>
      )}
    </div>
  );
}
