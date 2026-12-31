"use client";

import { useEffect, useRef, useState } from "react";

import {
  Bot,
  CircleHelp,
  History,
  ListTodo,
  ListTree,
  LoaderCircle,
  MessageSquare,
  Search,
  Send,
  Square,
  UserRound,
} from "lucide-react";

import { ModuleBlock, moduleToneClass } from "@/components/console/detail-layout";
import { IntentControls } from "@/components/console/exploration-graph";
import { MessageInput } from "@/components/console/message-input";
import { SessionTodosControl, type TodoGroup } from "@/components/console/session-todos-dialog";
import {
  SIDE_QUESTION_DIALOG_CLASS,
  SideQuestionWorkspace,
  SideTrigger,
} from "@/components/console/side-question-workspace";
import { ActivityTranscript } from "@/components/console/transcript";
import { TranscriptHistory } from "@/components/console/transcript-history";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useTailScroll } from "@/hooks/use-tail-scroll";
import {
  matchesQuery,
  matchesSession,
  mergeActivities,
  pendingApprovalSessions,
  summarizeTodoCounts,
} from "@/lib/agent-activity";
import { consoleCopy, taskAgentLabel } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import {
  type Activity,
  type ActivitySummary,
  chatExplorationMain,
  type Exploration,
  type ExplorationGraph,
  getExplorationActivityPage,
  getExplorationWorkerHistory,
  rerunBlockedExplorationIntents,
  stopExplorationMain,
  type WorkerHistoryItem,
} from "@/lib/runtime-api";
import { isBusyAgentState, statusBadgeClass } from "@/lib/task-status";
import { cn } from "@/lib/utils";

import { field, stateLabel } from "./task-controls";

function AgentStatus({ state }: { state: string }) {
  const { locale } = useLocale();
  const busy = isBusyAgentState(state);
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-1 rounded-full px-1.5 py-0.5 font-medium text-xs leading-4",
        statusBadgeClass(state),
      )}
    >
      {busy ? (
        <LoaderCircle aria-hidden className="size-3 motion-safe:animate-spin" />
      ) : (
        <span aria-hidden className="size-1.5 rounded-full bg-current" />
      )}
      {stateLabel(state, locale)}
    </span>
  );
}

export function Sessions({
  task,
  graph,
  live,
  summary,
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
  live: Activity[];
  summary: ActivitySummary;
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
  const [debounced, setDebounced] = useState("");
  const [side, setSide] = useState(false);
  const [input, setInput] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [workerFilter, setWorkerFilter] = useState("");
  const [historyQuery, setHistoryQuery] = useState("");
  const [historyDebounced, setHistoryDebounced] = useState("");
  const [page, setPage] = useState<{ items: Activity[]; hasMore: boolean; loading: boolean; error: string }>({
    items: [],
    hasMore: false,
    loading: true,
    error: "",
  });
  const [history, setHistory] = useState<{
    items: WorkerHistoryItem[];
    hasMore: boolean;
    loading: boolean;
    error: string;
  }>({
    items: [],
    hasMore: false,
    loading: true,
    error: "",
  });
  const [pinnedHistory, setPinnedHistory] = useState<WorkerHistoryItem>();
  const [retry, setRetry] = useState(0);
  const gen = useRef(0);
  const historyGen = useRef(0);
  const intents = graph.nodes.filter((n) => n.kind === "intent");
  const active = intents.find((n) => String(n.id) === session);
  const historical =
    history.items.find((item) => String(item.intent_id) === session) ??
    (pinnedHistory && String(pinnedHistory.intent_id) === session ? pinnedHistory : undefined);
  const approvals = pendingApprovalSessions(summary.approvals, graph.approval_states);
  function modelLabel(key: string, owner?: string) {
    const model = summary.models[key]?.model;
    if (model) return `${t("模型", "Model")} · ${model}`;
    const preview = modelDefaults[owner ?? key] ?? (owner ? modelDefaults.worker : undefined);
    return preview ? `${t("预设", "Default")} · ${preview}` : t("模型待定", "Model pending");
  }
  function liveState(key: string, state: string) {
    if (!online) return "connecting";
    return approvals.has(key) && isBusyAgentState(state) ? "approval" : state;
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
  const historicalTitle = historical
    ? `#${historical.intent_id} ${historical.summary || t("历史执行者", "Historical worker")}`
    : undefined;
  const title = selected?.title ?? historicalTitle;
  const sideLabel =
    session === "planner"
      ? t("询问规划者", "Ask Planner")
      : session === "mainagent"
        ? t("只读追问", "Read-only question")
        : historical || active?.state === "stopped"
          ? t("历史复盘", "Review history")
          : t("询问执行者", "Ask Worker");
  const sessionTodos = summary.todos;
  const knownTodoKeys = new Set<string>();
  const allTodoGroups: TodoGroup[] = [];
  for (const row of grouped) {
    if (row.key === "all") continue;
    knownTodoKeys.add(row.key);
    const entry = sessionTodos[row.key];
    if (entry && entry.items.length > 0) {
      allTodoGroups.push({ key: row.key, label: row.title, todos: entry });
    }
  }
  for (const [key, entry] of Object.entries(sessionTodos)) {
    if (!knownTodoKeys.has(key) && entry.items.length > 0) {
      allTodoGroups.push({ key, label: taskAgentLabel(locale, key), todos: entry });
    }
  }
  const activeTodos = session === "all" ? undefined : (sessionTodos[session] ?? null);

  useEffect(() => {
    const trimmed = query.trim();
    const id = window.setTimeout(() => setDebounced(trimmed), 300);
    return () => window.clearTimeout(id);
  }, [query]);

  useEffect(() => {
    const trimmed = historyQuery.trim();
    const id = window.setTimeout(() => setHistoryDebounced(trimmed), 300);
    return () => window.clearTimeout(id);
  }, [historyQuery]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: retry explicitly retriggers the initial page fetch
  useEffect(() => {
    const n = ++gen.current;
    setPage({ items: [], hasMore: false, loading: true, error: "" });
    void (async () => {
      try {
        const res = await getExplorationActivityPage(task.id, { session, q: debounced, limit: 50 });
        if (n !== gen.current) return;
        setPage({ items: res.items, hasMore: res.has_more, loading: false, error: "" });
      } catch (e) {
        if (n !== gen.current) return;
        setPage({ items: [], hasMore: false, loading: false, error: e instanceof Error ? e.message : String(e) });
      }
    })();
  }, [task.id, session, debounced, retry]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: revision changes archive the previous worker graph
  useEffect(() => {
    const n = ++historyGen.current;
    setHistory({ items: [], hasMore: false, loading: true, error: "" });
    void (async () => {
      try {
        const res = await getExplorationWorkerHistory(task.id, {
          q: historyDebounced,
          limit: 50,
          scope: "historical",
        });
        if (n !== historyGen.current) return;
        setHistory({ items: res.items, hasMore: res.has_more, loading: false, error: "" });
      } catch (e) {
        if (n !== historyGen.current) return;
        setHistory({
          items: [],
          hasMore: false,
          loading: false,
          error: e instanceof Error ? e.message : String(e),
        });
      }
    })();
  }, [task.id, task.revision, historyDebounced]);

  const shown = mergeActivities(
    page.items,
    live.filter((a) => matchesSession(a, session) && matchesQuery(a, debounced)),
  );

  async function loadOlder(force = false) {
    const first = shown[0];
    if (!first || page.loading || !page.hasMore || (page.error && !force)) return;
    const n = gen.current;
    setPage((prev) => ({ ...prev, loading: true, error: "" }));
    try {
      const res = await getExplorationActivityPage(task.id, { session, before: first.id, q: debounced, limit: 50 });
      if (n !== gen.current) return;
      setPage((prev) => ({
        items: mergeActivities(res.items, prev.items),
        hasMore: res.has_more,
        loading: false,
        error: "",
      }));
    } catch (e) {
      if (n !== gen.current) return;
      setPage((prev) => ({ ...prev, loading: false, error: e instanceof Error ? e.message : String(e) }));
    }
  }

  const { ref, onScroll, stick } = useTailScroll({
    resetKey: `${session}\n${debounced}`,
    firstId: shown[0]?.id,
    lastId: shown.at(-1)?.id,
    hasMore: page.hasMore && !page.error,
    loading: page.loading,
    onLoadOlder: () => void loadOlder(),
  });
  let emptyLabel: string = copy.emptyState;
  if (page.loading && !page.items.length) {
    emptyLabel = copy.loading;
  } else if (page.error || (session === "mainagent" && !debounced)) {
    emptyLabel = "";
  }

  async function loadOlderHistory() {
    const last = history.items.at(-1);
    if (!last || history.loading || !history.hasMore || history.error) return;
    const n = historyGen.current;
    setHistory((prev) => ({ ...prev, loading: true, error: "" }));
    try {
      const res = await getExplorationWorkerHistory(task.id, {
        before: last.intent_id,
        q: historyDebounced,
        limit: 50,
        scope: "historical",
      });
      if (n !== historyGen.current) return;
      setHistory((prev) => ({
        items: [...prev.items, ...res.items],
        hasMore: res.has_more,
        loading: false,
        error: "",
      }));
    } catch (e) {
      if (n !== historyGen.current) return;
      setHistory((prev) => ({ ...prev, loading: false, error: e instanceof Error ? e.message : String(e) }));
    }
  }
  function choose(id: string) {
    setQuery("");
    setDebounced("");
    setSide(false);
    setError("");
    setPinnedHistory(history.items.find((item) => String(item.intent_id) === id));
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
      <aside
        className={cn("flex min-h-0 flex-col overflow-hidden rounded-xl border shadow-xs", moduleToneClass("indigo"))}
      >
        <div className="border-indigo-200/70 border-b px-3 py-2.5 font-medium text-muted-foreground text-xs dark:border-indigo-400/20">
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
          {history.items.map((item) => (
            <option value={String(item.intent_id)} key={`history-${item.intent_id}`}>
              [{stateLabel(item.state, locale)}] #{item.intent_id}{" "}
              {item.summary ? item.summary : t("历史执行者", "Historical worker")} · {t("修订", "Rev")} {item.revision}
            </option>
          ))}
        </select>
        <div className="hidden min-h-0 space-y-1 overflow-y-auto p-2 lg:block">
          {fixedSessions.map(({ key, title, icon: Icon, state, model }) => {
            const todoList = key === "all" ? undefined : sessionTodos[key];
            const todoCounts = todoList && todoList.items.length > 0 ? summarizeTodoCounts(todoList.items) : null;
            return (
              <button
                key={key}
                type="button"
                aria-label={title}
                aria-description={state ? [stateLabel(state, locale), model].join(" · ") : undefined}
                aria-pressed={session === key}
                className={cn(
                  "flex w-full items-center gap-2 rounded-md p-2 text-left text-sm hover:bg-background/70",
                  session === key && "bg-background/85 font-medium shadow-xs",
                )}
                onClick={() => choose(key)}
              >
                <Icon className="size-4 shrink-0 text-muted-foreground" />
                <span className="min-w-0 flex-1">
                  <span className="flex items-center justify-between gap-1">
                    <span className="truncate">{title}</span>
                    <span className="flex shrink-0 items-center gap-1">
                      {todoCounts && (
                        <span
                          className={cn(
                            "inline-flex shrink-0 items-center gap-0.5 font-mono text-[11px]",
                            todoCounts.completed === todoCounts.total
                              ? "text-emerald-600 dark:text-emerald-400"
                              : "text-muted-foreground",
                          )}
                        >
                          <ListTodo className="size-3" />
                          {todoCounts.completed}/{todoCounts.total}
                        </span>
                      )}
                      {state && <AgentStatus state={state} />}
                    </span>
                  </span>
                  {model && (
                    <span className="mt-1 block truncate text-muted-foreground text-xs" title={model}>
                      {model}
                    </span>
                  )}
                </span>
              </button>
            );
          })}
          <div className="mt-2 flex items-center justify-between border-indigo-200/70 border-t px-2 pt-3 pb-1 font-medium text-muted-foreground text-xs dark:border-indigo-400/20">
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
            .map(({ key, title, state, model, owner }) => {
              const todoList = sessionTodos[key];
              const todoCounts = todoList && todoList.items.length > 0 ? summarizeTodoCounts(todoList.items) : null;
              return (
                <button
                  key={key}
                  type="button"
                  aria-pressed={key === session}
                  className={cn(
                    "flex w-full items-start gap-2 rounded-md p-2 text-left hover:bg-background/70",
                    key === session && "bg-background/85 font-medium shadow-xs",
                  )}
                  onClick={() => choose(key)}
                >
                  <UserRound className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
                  <span className="min-w-0 flex-1">
                    <span className="wrap-anywhere line-clamp-2">{title}</span>
                    <span className="mt-1 flex flex-wrap items-center gap-1 text-muted-foreground text-xs">
                      {taskAgentLabel(locale, owner)} · <AgentStatus state={state} />
                      {todoCounts && (
                        <span
                          className={cn(
                            "ml-auto inline-flex shrink-0 items-center gap-0.5 font-mono text-[11px]",
                            todoCounts.completed === todoCounts.total
                              ? "text-emerald-600 dark:text-emerald-400"
                              : "text-muted-foreground",
                          )}
                        >
                          <ListTodo className="size-3" />
                          {todoCounts.completed}/{todoCounts.total}
                        </span>
                      )}
                    </span>
                    <span className="mt-1 block truncate text-muted-foreground text-xs" title={model}>
                      {model}
                    </span>
                  </span>
                </button>
              );
            })}
          {((task.revision ?? 1) > 1 || history.items.length > 0 || historyQuery || history.error) && (
            <>
              <div className="mt-2 flex items-center justify-between border-indigo-200/70 border-t px-2 pt-3 pb-1 font-medium text-muted-foreground text-xs dark:border-indigo-400/20">
                {t("历史执行者", "Historical workers")}
                {history.items.length > 0 && <span>{history.items.length}</span>}
              </div>
              <Input
                className="h-8 text-xs"
                placeholder={t("搜索历史结果", "Search past results")}
                value={historyQuery}
                onChange={(e) => setHistoryQuery(e.target.value)}
              />
              {history.error && (
                <p role="alert" className="px-2 text-destructive text-xs">
                  {history.error}
                </p>
              )}
              {history.loading && !history.items.length && (
                <p className="px-2 py-1 text-muted-foreground text-xs">{t("加载中…", "Loading…")}</p>
              )}
              {!history.loading && !history.error && !history.items.length && (
                <p className="px-2 py-1 text-muted-foreground text-xs">
                  {historyDebounced
                    ? t("没有匹配的历史执行者", "No matching historical workers")
                    : t("暂无历史执行者", "No historical workers")}
                </p>
              )}
              {history.items.map((item) => {
                const key = String(item.intent_id);
                return (
                  <button
                    key={key}
                    type="button"
                    aria-pressed={key === session}
                    className={cn(
                      "flex w-full items-start gap-2 rounded-md p-2 text-left hover:bg-background/70",
                      key === session && "bg-background/85 font-medium shadow-xs",
                    )}
                    onClick={() => choose(key)}
                  >
                    <History className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
                    <span className="min-w-0 flex-1">
                      <span className="wrap-anywhere line-clamp-2">
                        #{item.intent_id} {item.summary ? item.summary : t("历史执行者", "Historical worker")}
                      </span>
                      <span className="mt-1 flex flex-wrap items-center gap-1 text-muted-foreground text-xs">
                        {t("修订", "Rev")} {item.revision} · {taskAgentLabel(locale, item.owner)} ·{" "}
                        <AgentStatus state={item.state} />
                      </span>
                      {(Boolean(item.output) || Boolean(item.last_error) || Boolean(item.latest)) && (
                        <span className="mt-1 line-clamp-2 text-muted-foreground text-xs">
                          {item.last_error ? item.last_error : item.output ? item.output : item.latest}
                        </span>
                      )}
                    </span>
                  </button>
                );
              })}
              {history.hasMore && (
                <button
                  type="button"
                  className="w-full rounded-md px-2 py-1.5 text-left text-muted-foreground text-xs hover:bg-background/70"
                  disabled={history.loading}
                  onClick={() => void loadOlderHistory()}
                >
                  {history.loading ? t("加载中…", "Loading…") : t("加载更多历史执行者", "Load more historical workers")}
                </button>
              )}
            </>
          )}
        </div>
      </aside>
      <div
        className={cn(
          "flex h-[68dvh] min-h-96 min-w-0 flex-col overflow-hidden rounded-xl border shadow-xs lg:h-full lg:min-h-0",
          moduleToneClass("teal"),
        )}
      >
        <header className="flex min-w-0 flex-wrap items-center gap-2 border-teal-200/70 border-b px-3 py-2 dark:border-teal-400/20">
          <div className="flex min-w-0 flex-1 items-center gap-2 max-sm:basis-full">
            <div className="min-w-0 flex-1">
              <h2 className="truncate font-semibold" title={title}>
                {title}
              </h2>
              {(task.execution_count ?? 0) > 1 && task.run_ordinal ? (
                <p className="text-muted-foreground text-xs">
                  {t(`重复任务第 ${task.run_ordinal} 轮`, `Repeat run ${task.run_ordinal}`)}
                </p>
              ) : null}
              {selected?.model && <p className="wrap-anywhere text-muted-foreground text-xs">{selected.model}</p>}
            </div>
            {(selected?.state || historical?.state) && (
              <AgentStatus state={selected?.state || historical?.state || ""} />
            )}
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
          <SessionTodosControl
            key={session}
            title={title ?? session}
            todos={activeTodos}
            groups={session === "all" ? allTodoGroups : undefined}
          />
          {session === "mainagent" ? (
            <SideTrigger busy={running} open={() => setSide(true)} />
          ) : (
            (session === "planner" || active || historical) && (
              <Button size="sm" variant="outline" onClick={() => setSide(true)}>
                <CircleHelp />
                {sideLabel}
              </Button>
            )
          )}
        </header>
        {error && (
          <p role="alert" className="p-2 text-destructive text-xs">
            {error}
          </p>
        )}
        {active && (
          <div className="space-y-2 border-teal-200/70 border-b bg-background/55 p-3 text-xs dark:border-teal-400/20 dark:bg-background/30">
            <p className="wrap-anywhere max-h-24 overflow-auto whitespace-pre-wrap">
              {field(active, "detail") || field(active)}
            </p>
            {active.blocked_reason && <p className="text-destructive">{active.blocked_reason}</p>}
            {task.status === "open" && (
              <IntentControls key={active.id} node={active} explorationId={task.id} onReload={reload} />
            )}
          </div>
        )}
        {historical && (
          <div className="space-y-2 border-teal-200/70 border-b bg-background/55 p-3 text-xs dark:border-teal-400/20 dark:bg-background/30">
            <p className="text-muted-foreground">
              {t("历史执行结果", "Historical result")} · {t("修订", "Rev")} {historical.revision}
              {historical.steps > 0 ? ` · ${historical.steps} ${t("步", "steps")}` : ""}
            </p>
            <p className="wrap-anywhere max-h-24 overflow-auto whitespace-pre-wrap">
              {historical.detail || historical.summary}
            </p>
            {historical.output && (
              <p className="wrap-anywhere max-h-32 overflow-auto whitespace-pre-wrap">{historical.output}</p>
            )}
            {historical.last_error && <p className="text-destructive">{historical.last_error}</p>}
            {historical.blocked_reason && <p className="text-destructive">{historical.blocked_reason}</p>}
          </div>
        )}
        <div ref={ref} onScroll={onScroll} className="wrap-anywhere min-h-0 flex-1 overflow-auto p-3">
          <TranscriptHistory
            loading={page.loading}
            hasMore={page.hasMore}
            error={page.error}
            onRetry={() => (page.items.length ? void loadOlder(true) : setRetry((r) => r + 1))}
          />
          {session === "mainagent" && !debounced && !page.hasMore && !(page.loading && !page.items.length) && (
            <ModuleBlock className="mb-4" title={t("任务目标", "Task goal")}>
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
            </ModuleBlock>
          )}
          <ActivityTranscript
            key={session}
            activities={shown}
            foldAgentTools={!debounced}
            approvalStates={graph.approval_states}
            emptyLabel={emptyLabel}
          />
        </div>
        {session === "mainagent" && (
          <form
            className="flex gap-2 border-teal-200/70 border-t bg-background/40 p-3 dark:border-teal-400/20 dark:bg-background/20"
            onSubmit={(e) => {
              e.preventDefault();
              if (!input.trim() || running || busy) return;
              void act(async () => {
                await chatExplorationMain(task.id, input.trim());
                setInput("");
                stick();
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
        <DialogContent className={SIDE_QUESTION_DIALOG_CLASS} aria-describedby={undefined}>
          <DialogHeader className="shrink-0 border-violet-200/70 border-b px-5 py-4 pr-12 dark:border-violet-400/20">
            <DialogTitle className="min-w-0 wrap-anywhere leading-snug">
              {sideLabel} · {title}
            </DialogTitle>
          </DialogHeader>
          <SideQuestionWorkspace
            key={`${task.id}/${session}/${task.revision}/${active?.attempt_id ?? historical?.attempt_id ?? 0}`}
            mode="exploration"
            targetId={task.id}
            intentId={active?.id ?? historical?.intent_id}
            role={session}
            stateLabel={stateLabel}
            onDraft={(text) => {
              setInput((old) => [old, text].filter(Boolean).join("\n"));
              choose("mainagent");
            }}
          />
          <DialogFooter className="mx-0 mb-0 shrink-0 border-violet-200/70 border-t px-5 py-3 dark:border-violet-400/20">
            <Button type="button" variant="outline" onClick={() => setSide(false)}>
              {t("返回会话", "Back")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
