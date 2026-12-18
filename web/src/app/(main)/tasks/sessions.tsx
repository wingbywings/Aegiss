"use client";

import { useEffect, useRef, useState } from "react";

import { Bot, CircleHelp, ListTree, LoaderCircle, MessageSquare, Search, Send, Square, UserRound } from "lucide-react";

import { IntentControls } from "@/components/console/exploration-graph";
import { MessageInput } from "@/components/console/message-input";
import { SideQuestionWorkspace } from "@/components/console/side-question-workspace";
import { ActivityTranscript } from "@/components/console/transcript";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { pendingApprovalSessions, sessionModels } from "@/lib/agent-activity";
import { consoleCopy, taskAgentLabel, taskRoundTitle } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import {
  type Activity,
  chatExplorationMain,
  type Exploration,
  type ExplorationGraph,
  rerunBlockedExplorationIntents,
  stopExplorationMain,
} from "@/lib/runtime-api";

import { field, intentColors, stateLabel } from "./task-controls";

const busyStates = new Set(["running", "decomposing", "planning", "verifying", "finalizing"]);

function AgentStatus({ state }: { state: string }) {
  const { locale } = useLocale();
  const busy = busyStates.has(state);
  return (
    <span
      className={
        "inline-flex shrink-0 items-center gap-1 text-xs" +
        (busy ? "text-blue-600 dark:text-blue-400" : (intentColors[state] ?? "text-muted-foreground"))
      }
    >
      {busy && <LoaderCircle aria-hidden className="size-3.5 motion-safe:animate-spin" />}
      {stateLabel(state, locale)}
    </span>
  );
}

export function Sessions({
  task,
  graph,
  acts,
  modelDefaults,
  running,
  plannerPhase,
  online,
  reload,
  session,
  select,
}: {
  task: Exploration;
  graph: ExplorationGraph;
  acts: Activity[];
  modelDefaults: Record<string, string>;
  running: boolean;
  plannerPhase: string;
  online: boolean;
  reload: () => Promise<void>;
  session: string;
  select: (value: string) => void;
}) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const copy = consoleCopy[locale];
  const [query, setQuery] = useState("");
  const [side, setSide] = useState(false);
  const [input, setInput] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [workerFilter, setWorkerFilter] = useState("");
  const list = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  const intents = graph.nodes.filter((n) => n.kind === "intent");
  const active = intents.find((n) => String(n.id) === session);
  const approvals = pendingApprovalSessions(acts, graph.approval_states);
  const models = sessionModels(acts);
  function modelLabel(key: string, owner?: string) {
    const model = models.get(key)?.model;
    if (model) return `${t("模型", "Model")} · ${model}`;
    const preview = modelDefaults[owner ?? key] ?? (owner ? modelDefaults.worker : undefined);
    return preview ? `${t("预设", "Default")} · ${preview}` : t("模型待定", "Model pending");
  }
  function liveState(key: string, state: string) {
    if (!online) return "connecting";
    return approvals.has(key) && busyStates.has(state) ? "approval" : state;
  }
  const plannerState = task.status !== "open" ? task.status : liveState("planner", plannerPhase);
  const workerState = (id: number, state: string) => {
    if (state !== "open" && state !== "running") return state;
    if (task.status !== "open") return task.status === "paused" ? "paused" : "stopped";
    return liveState(String(id), state === "open" ? "queued" : state);
  };
  const fixedSessions = [
    {
      key: "mainagent",
      title: t("主会话", "Main"),
      icon: MessageSquare,
      state: liveState("mainagent", running ? "running" : "idle"),
      model: modelLabel("mainagent"),
    },
    {
      key: "planner",
      title: copy.tasks.planner,
      icon: ListTree,
      state: plannerState,
      model: modelLabel("planner"),
    },
    { key: "all", title: t("全部动态", "All activity"), icon: Bot, state: "", model: "" },
  ];
  const workers = intents.map((n) => ({
    key: String(n.id),
    title: `#${n.id} ${field(n)}`,
    state: workerState(n.id, n.state),
    model: modelLabel(String(n.id), n.owner || "worker"),
    owner: n.owner,
  }));
  const grouped = [...fixedSessions, ...workers];
  const selected = grouped.find((row) => row.key === session);
  const title = selected?.title;
  const shown = acts
    .filter((a) => {
      if (a.kind === "model") return false;
      if (session === "all") return true;
      if (a.kind === "usage") return false;
      if (session === "mainagent") return a.worker === "human" || a.worker === "mainagent";
      if (session === "planner") return a.worker === "planner";
      return !!active && a.node_id === active.id;
    })
    .filter((a) => {
      if (!query) return true;
      const title = a.kind === "round" ? taskRoundTitle(locale, a.summary) : "";
      return [a.summary, a.detail, a.tool, title].join(" ").toLowerCase().includes(query.toLowerCase());
    });
  const last = shown.at(-1)?.id;
  // biome-ignore lint/correctness/useExhaustiveDependencies: scroll on new events and when returning to the transcript
  useEffect(() => {
    if (list.current && follow.current) list.current.scrollTop = list.current.scrollHeight;
  }, [last, session, side]);
  function choose(id: string) {
    follow.current = true;
    setQuery("");
    setSide(false);
    setError("");
    select(id);
  }
  async function act(fn: () => Promise<unknown>) {
    if (busy) return;
    setError("");
    setBusy(true);
    try {
      await fn();
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="grid min-w-0 gap-3 lg:h-[calc(100dvh-10rem)] lg:min-h-96 lg:grid-cols-[15rem_minmax(0,1fr)]">
      <aside className="flex min-h-0 flex-col overflow-hidden rounded-lg border bg-card">
        <div className="border-b px-3 py-2.5 font-medium text-muted-foreground text-xs">
          {t("会话列表", "Sessions")} · {intents.length} {t("名执行者", intents.length === 1 ? "Worker" : "Workers")}
        </div>
        <select
          aria-label={t("选择会话", "Select session")}
          className="m-2 min-w-0 rounded-md border bg-background p-2 lg:hidden"
          value={session}
          onChange={(e) => choose(e.target.value)}
        >
          {grouped.map((row) => (
            <option value={row.key} key={row.key}>
              {row.state && `[${stateLabel(row.state, locale)}] `}
              {row.title}
              {row.model && ` · ${row.model}`}
            </option>
          ))}
        </select>
        <div className="hidden min-h-0 space-y-1 overflow-y-auto p-2 lg:block">
          {fixedSessions.map(({ key, title, icon: Icon, state, model }) => (
            <button
              key={key}
              type="button"
              aria-label={title}
              aria-description={state ? [stateLabel(state, locale), model].join(" · ") : undefined}
              aria-pressed={session === key}
              className={
                "flex w-full items-center gap-2 rounded-md p-2 text-left text-sm hover:bg-accent" +
                (session === key ? "bg-accent font-medium" : "")
              }
              onClick={() => choose(key)}
            >
              <Icon className="size-4 shrink-0 text-muted-foreground" />
              <span className="min-w-0 flex-1">
                <span className="flex items-center justify-between gap-1">
                  <span className="truncate">{title}</span>
                  {state && <AgentStatus state={state} />}
                </span>
                {model && (
                  <span className="mt-1 block truncate text-muted-foreground text-xs" title={model}>
                    {model}
                  </span>
                )}
              </span>
            </button>
          ))}
          <div className="mt-2 flex items-center justify-between border-t px-2 pt-3 pb-1 font-medium text-muted-foreground text-xs">
            {copy.tasks.worker} · {intents.length}
            {task.status === "open" && intents.some((i) => i.state === "blocked") && (
              <button
                type="button"
                className="hover:underline"
                disabled={busy}
                onClick={() =>
                  void act(async () => {
                    await rerunBlockedExplorationIntents(task.id);
                    await reload();
                  })
                }
              >
                {t("重跑受阻项", "Retry blocked")}
              </button>
            )}
          </div>
          {intents.length > 6 && (
            <Input
              className="h-8 text-xs"
              placeholder={t("搜索意图", "Search intents")}
              value={workerFilter}
              onChange={(e) => setWorkerFilter(e.target.value)}
            />
          )}
          {workers
            .filter((row) => row.title.toLowerCase().includes(workerFilter.toLowerCase()))
            .map(({ key, title, state, model, owner }) => (
              <button
                key={key}
                type="button"
                aria-pressed={key === session}
                className={
                  "flex w-full items-start gap-2 rounded-md p-2 text-left hover:bg-accent" +
                  (key === session ? "bg-accent font-medium" : "")
                }
                onClick={() => choose(key)}
              >
                <UserRound className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
                <span className="min-w-0">
                  <span className="wrap-anywhere line-clamp-2">{title}</span>
                  <span className="mt-1 flex flex-wrap items-center gap-1 text-muted-foreground text-xs">
                    {taskAgentLabel(locale, owner)} · <AgentStatus state={state} />
                  </span>
                  <span className="mt-1 block truncate text-muted-foreground text-xs" title={model}>
                    {model}
                  </span>
                </span>
              </button>
            ))}
        </div>
      </aside>
      <div className="flex h-[68dvh] min-h-96 min-w-0 flex-col overflow-hidden rounded-lg border bg-card lg:h-full lg:min-h-0">
        <header className="flex min-w-0 flex-wrap items-center gap-2 border-b px-3 py-2">
          <div className="flex min-w-0 flex-1 items-center gap-2 max-sm:basis-full">
            <div className="min-w-0 flex-1">
              <h2 className="truncate font-semibold" title={title}>
                {title}
              </h2>
              {selected?.model && <p className="wrap-anywhere text-muted-foreground text-xs">{selected.model}</p>}
            </div>
            {selected?.state && <AgentStatus state={selected.state} />}
          </div>
          <div className="relative max-sm:flex-1">
            <Search className="absolute top-2 left-2 size-3.5 text-muted-foreground" />
            <Input
              type="search"
              placeholder={t("搜索动态", "Search activity")}
              className="h-8 pl-7 text-xs sm:w-32"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>
          {session !== "all" && (
            <Button size="sm" variant="outline" onClick={() => setSide(true)}>
              <CircleHelp />
              {copy.tasks.tabSide}
            </Button>
          )}
        </header>
        {error && (
          <p role="alert" className="p-2 text-destructive text-xs">
            {error}
          </p>
        )}
        {active && (
          <div className="space-y-2 border-b bg-muted/25 p-3 text-xs">
            <p className="wrap-anywhere max-h-24 overflow-auto whitespace-pre-wrap">
              {field(active, "detail") || field(active)}
            </p>
            {active.blocked_reason && <p className="text-destructive">{active.blocked_reason}</p>}
            {task.status === "open" && (
              <IntentControls key={active.id} node={active} explorationId={task.id} onReload={reload} />
            )}
          </div>
        )}
        <div
          ref={list}
          onScroll={(e) => {
            const el = e.currentTarget;
            follow.current = el.scrollHeight - el.clientHeight - el.scrollTop < 60;
          }}
          className="wrap-anywhere min-h-0 flex-1 overflow-auto p-3"
        >
          {session === "mainagent" && !query && (
            <div className="mb-4 space-y-2 rounded-lg bg-muted/45 p-4">
              <p className="font-medium text-muted-foreground text-xs">{t("任务目标", "Task goal")}</p>
              <p className="whitespace-pre-wrap">{task.goal}</p>
              {task.description && (
                <p className="whitespace-pre-wrap text-muted-foreground text-xs">{task.description}</p>
              )}
              {task.summary && <p className="whitespace-pre-wrap border-t pt-2">{task.summary}</p>}
              <button
                type="button"
                onClick={() => choose("planner")}
                className="font-medium text-primary text-xs hover:underline"
              >
                {t("查看规划过程", "View planning")} →
              </button>
            </div>
          )}
          <ActivityTranscript
            key={session}
            activities={shown}
            foldAgentTools={!query}
            approvalStates={graph.approval_states}
            emptyLabel={session === "mainagent" && !query ? "" : copy.emptyState}
          />
        </div>
        {session === "mainagent" && (
          <form
            className="flex gap-2 border-t p-3"
            onSubmit={(e) => {
              e.preventDefault();
              if (!input.trim() || running || busy) return;
              void act(async () => {
                await chatExplorationMain(task.id, input.trim());
                setInput("");
                follow.current = true;
              });
            }}
          >
            <MessageInput
              className="min-w-0 flex-1"
              placeholder={copy.tasks.mainChatPlaceholder}
              value={input}
              onChange={(e) => setInput(e.target.value)}
            />
            {running ? (
              <Button
                type="button"
                variant="destructive"
                disabled={busy}
                onClick={() => void act(() => stopExplorationMain(task.id))}
              >
                <Square />
                {copy.tasks.stopMainBtn}
              </Button>
            ) : (
              <Button type="submit" disabled={busy || !input.trim()}>
                <Send />
                {t("发送", "Send")}
              </Button>
            )}
          </form>
        )}
      </div>
      <Dialog open={side && session !== "all"} onOpenChange={setSide}>
        <DialogContent className="sm:max-w-2xl" aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>
              {copy.tasks.tabSide} · {title}
            </DialogTitle>
          </DialogHeader>
          <SideQuestionWorkspace
            key={session}
            mode="exploration"
            targetId={task.id}
            intentId={active?.id}
            role={session}
          />
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setSide(false)}>
              {t("返回会话", "Back")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
