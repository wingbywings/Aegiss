"use client";

import { useState } from "react";

import { ChevronDown, ChevronRight, ShieldAlert, Terminal, User, Wrench } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { activityAgent, groupAgentTools } from "@/lib/agent-activity";
import { consoleCopy, taskAgentLabel, taskRoundTitle } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import { type Activity, decideApprovalRequest } from "@/lib/runtime-api";
import { toolResultPreview } from "@/lib/tool-error";

import Markdown from "./markdown";
import { AttachmentActivity } from "./task-attachments";

const agentLabels = {
  zh: {
    chat: { text: "处理进展", result: "本轮结论" },
    planner: { text: "规划进展", result: "本轮结论" },
    worker: { text: "工作进展", result: "执行结果" },
  },
  en: {
    chat: { text: "Progress", result: "Conclusion" },
    planner: { text: "Planning update", result: "Round summary" },
    worker: { text: "Progress", result: "Result" },
  },
};

type InlineApprovalPayload = {
  request_id?: number;
  tool?: string;
  reason?: string;
  status?: string;
  input?: unknown;
};

// Persisted activities can contain empty strings for optional fields.
function firstText(...values: (string | undefined)[]) {
  return values.find((value) => value?.trim()) ?? "";
}

export function ActivityTranscript({
  activities,
  emptyLabel,
  approvalStates,
  foldAgentTools = false,
}: {
  foldAgentTools?: boolean;
  approvalStates?: Record<number, string>;
  activities: Activity[];
  emptyLabel: string;
}) {
  const { locale } = useLocale();
  const aCopy = consoleCopy[locale].approvals;
  const thinkingLabel = locale === "zh" ? "思考过程" : "Thinking";
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [decided, setDecided] = useState<Record<number, string>>({});
  const [issue, setIssue] = useState("");
  const [busyId, setBusyId] = useState<number | null>(null);

  if (activities.length === 0) {
    return <p className="py-8 text-center text-sm text-muted-foreground">{emptyLabel}</p>;
  }

  async function handleInlineDecide(reqId: number, decision: "approve" | "deny") {
    setIssue("");
    setBusyId(reqId);
    try {
      await decideApprovalRequest(reqId, decision);
      setDecided((prev) => ({ ...prev, [reqId]: decision === "approve" ? "approved" : "denied" }));
    } catch (e) {
      setIssue(String(e));
    } finally {
      setBusyId(null);
    }
  }

  function renderActivity(item: Activity) {
    if (item.kind === "attachments") return <AttachmentActivity key={item.id} item={item} />;
    const agent = activityAgent(item);
    const worker = agent === "planner" || agent === "worker" ? taskAgentLabel(locale, item.worker) : item.worker;
    if (item.kind === "approval_request") {
      let payload: InlineApprovalPayload = {};
      try {
        payload = JSON.parse(item.detail ?? "{}") as InlineApprovalPayload;
      } catch {
        // fallback
      }
      const reqId = payload.request_id ?? 0;
      const status = firstText(
        reqId > 0 ? (decided[reqId] ?? approvalStates?.[reqId]) : undefined,
        payload.status,
        "pending",
      );
      return (
        <div key={item.id} className="rounded-xl border border-amber-500/40 bg-amber-500/5 px-4 py-3 text-xs space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex min-w-0 flex-wrap items-center gap-2">
              <ShieldAlert className="size-4 text-amber-500" />
              <Badge variant="outline" className="h-auto max-w-full whitespace-normal wrap-anywhere">
                {firstText(payload.tool, item.tool, "tool")}
              </Badge>
              {worker && <span className="wrap-anywhere text-muted-foreground">@{worker}</span>}
              {payload.reason && <span className="wrap-anywhere font-medium">{payload.reason}</span>}
            </div>
            <Badge variant={status === "approved" ? "default" : status === "denied" ? "destructive" : "secondary"}>
              {status}
            </Badge>
          </div>
          {payload.input !== undefined && (
            <pre className="max-h-36 overflow-auto rounded-md bg-background/80 p-2 font-mono text-[11px] whitespace-pre-wrap">
              {typeof payload.input === "string" ? payload.input : JSON.stringify(payload.input, null, 2)}
            </pre>
          )}
          {reqId > 0 && status === "pending" && (
            <div className="flex items-center gap-2">
              <Button size="sm" disabled={busyId === reqId} onClick={() => void handleInlineDecide(reqId, "approve")}>
                {aCopy.approve}
              </Button>
              <Button
                size="sm"
                variant="destructive"
                disabled={busyId === reqId}
                onClick={() => void handleInlineDecide(reqId, "deny")}
              >
                {aCopy.deny}
              </Button>
            </div>
          )}
        </div>
      );
    }

    if (item.kind === "round")
      return (
        <div
          key={item.id}
          className="flex items-center gap-2 text-xs text-muted-foreground before:h-px before:flex-1 before:bg-border after:h-px after:flex-1 after:bg-border"
        >
          {taskRoundTitle(locale, item.summary)} · {new Date(item.created_at).toLocaleTimeString()}
        </div>
      );
    const isCollapsible = item.kind === "thinking" || item.kind === "tool_use" || item.kind === "tool_result";
    const isOpen = !!expanded[item.id];
    const toggle = () => setExpanded((prev) => ({ ...prev, [item.id]: !prev[item.id] }));

    if (item.kind === "user") {
      return (
        <div key={item.id} className="flex justify-end">
          <div className="max-w-2xl rounded-xl border bg-primary/10 px-4 py-2.5 text-sm">
            <div className="mb-1 flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
              <User className="size-3" />
              <span>{firstText(item.worker, "human")}</span>
              <span>·</span>
              <span>{new Date(item.created_at).toLocaleTimeString()}</span>
            </div>
            <div className="wrap-anywhere whitespace-pre-wrap">{firstText(item.detail, item.summary)}</div>
          </div>
        </div>
      );
    }

    const body = firstText(item.detail, item.summary);
    if (isCollapsible) {
      const thinking = agent === "chat" && item.kind === "thinking";
      return (
        <div key={item.id} className="rounded-lg border bg-muted/25 px-3 py-2 text-xs">
          <button
            type="button"
            onClick={toggle}
            aria-expanded={isOpen}
            className="flex w-full items-center justify-between gap-2 text-left"
          >
            <div className="flex min-w-0 items-center gap-2">
              {isOpen ? <ChevronDown className="size-3.5 shrink-0" /> : <ChevronRight className="size-3.5 shrink-0" />}
              {item.tool ? (
                <Wrench className="size-3.5 shrink-0 text-muted-foreground" />
              ) : (
                <Terminal className="size-3.5 shrink-0 text-muted-foreground" />
              )}
              <Badge
                variant={item.is_error ? "destructive" : "secondary"}
                className="h-auto max-w-[65%] text-[10px]"
                title={item.tool}
              >
                <span className={isOpen ? "wrap-anywhere whitespace-normal" : "truncate"}>
                  {thinking ? thinkingLabel : firstText(item.tool, item.kind)}
                </span>
              </Badge>
              {worker && agent !== "chat" && (
                <span className="shrink-0 whitespace-nowrap text-muted-foreground">@{worker}</span>
              )}
              {!thinking && (
                <span
                  className={
                    item.kind === "tool_result" && item.is_error
                      ? "line-clamp-2 font-mono text-destructive"
                      : "truncate font-mono text-foreground/90"
                  }
                >
                  {item.kind === "tool_result" ? toolResultPreview(item) : item.summary}
                </span>
              )}
            </div>
            <span className="shrink-0 text-[11px] text-muted-foreground">
              {new Date(item.created_at).toLocaleTimeString()}
            </span>
          </button>
          {isOpen && body && (
            <pre className="mt-2 max-h-72 overflow-auto rounded-md border bg-background p-2.5 font-mono text-[11px] leading-relaxed whitespace-pre-wrap">
              {body}
            </pre>
          )}
        </div>
      );
    }

    let label = firstText(item.kind, "event");
    let style = "bg-card";
    let variant: "outline" | "destructive" | "default" = "outline";
    if (item.is_error) {
      variant = "destructive";
      if (agent === "chat") {
        label = locale === "zh" ? "执行出错" : "Error";
        style = "border-l-4 border-l-destructive bg-destructive/5";
      }
    } else if (agent && (item.kind === "text" || item.kind === "result")) {
      label = agentLabels[locale][agent][item.kind];
      variant = "default";
      style =
        item.kind === "result" && agent !== "planner"
          ? "border-l-4 border-l-emerald-500 bg-emerald-500/10"
          : "border-l-4 border-l-blue-500 bg-blue-500/5";
    }
    return (
      <div key={item.id} className={"rounded-xl border px-4 py-3 text-sm " + style}>
        <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
          <div className="flex min-w-0 items-center gap-2">
            <Badge variant={variant} className="text-[10px]">
              {label}
            </Badge>
            {worker && <span className="wrap-anywhere font-medium text-foreground/80">{worker}</span>}
          </div>
          <div className="flex items-center gap-2">
            {item.input_tokens || item.output_tokens ? (
              <span className="font-mono">
                {item.input_tokens ?? 0} in / {item.output_tokens ?? 0} out
              </span>
            ) : null}
            <span>{new Date(item.created_at).toLocaleTimeString()}</span>
          </div>
        </div>
        {body ? <Markdown text={body} /> : null}
      </div>
    );
  }

  const rows = foldAgentTools ? groupAgentTools(activities) : activities;
  return (
    <div className="space-y-2.5">
      {issue && (
        <p role="alert" className="text-destructive text-xs">
          {issue}
        </p>
      )}
      {rows.map((row) => {
        if (!("items" in row)) return renderActivity(row);
        const first = row.items[0];
        const agent = activityAgent(first);
        const taskLabel = agent === "planner" ? consoleCopy[locale].tasks.planner : `#${first.node_id}`;
        const groupKey = `tools-${first.id}`;
        const open = !!expanded[groupKey];
        const Chevron = open ? ChevronDown : ChevronRight;
        return (
          <div key={groupKey} className="min-w-0 rounded-lg border bg-muted/20 text-xs">
            <button
              type="button"
              aria-expanded={open}
              onClick={() => setExpanded((prev) => ({ ...prev, [groupKey]: !open }))}
              className="flex w-full items-center gap-2 whitespace-nowrap px-3 py-2 text-left text-muted-foreground hover:text-foreground"
            >
              <Chevron className="size-3.5 shrink-0" />
              <Wrench className="size-3.5 shrink-0" />
              <span className="shrink-0 font-medium">
                {locale === "zh" ? `${row.calls} 次工具调用` : `${row.calls} tool call${row.calls === 1 ? "" : "s"}`}
              </span>
              {row.errors > 0 && (
                <span className="shrink-0 font-medium text-destructive">
                  {locale === "zh" ? `${row.errors} 次失败` : `${row.errors} failed`}
                </span>
              )}
              <span className="truncate font-mono">{row.tools.join(" · ")}</span>
              <span className="ml-auto shrink-0">
                {agent === "chat" ? new Date(first.created_at).toLocaleTimeString() : taskLabel}
              </span>
            </button>
            {open && <div className="space-y-1 border-t p-2">{row.items.map(renderActivity)}</div>}
          </div>
        );
      })}
    </div>
  );
}
