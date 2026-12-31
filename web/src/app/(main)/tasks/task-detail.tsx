"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import Link from "next/link";
import { useSearchParams } from "next/navigation";

import {
  AlertTriangle,
  BookOpen,
  CheckCircle2,
  ChevronRight,
  Circle,
  Download,
  Eye,
  Files,
  GitBranch,
  LayoutDashboard,
  MessagesSquare,
  Plus,
  RefreshCw,
  ShieldCheck,
  Terminal,
  Zap,
} from "lucide-react";

import { ApprovalFocus, ApprovalHistory, PendingApprovals } from "@/components/console/approval-records";
import { ClampContent } from "@/components/console/clamp-content";
import { DeleteResource } from "@/components/console/delete-resource";
import { DeliveryPreviewDialog, deliveryDownloadUrl } from "@/components/console/delivery-preview-dialog";
import { BackButton, ListPager, ModuleBlock, ModuleCard, usePagedItems } from "@/components/console/detail-layout";
import { DomainKnowledge } from "@/components/console/domain-knowledge";
import { ExplorationGraphView } from "@/components/console/exploration-graph";
import Markdown from "@/components/console/markdown";
import { PublishDeliveryButton } from "@/components/console/publish-delivery";
import { DependencyList } from "@/components/console/task-dependencies";
import { TaskSandboxControl } from "@/components/console/task-sandbox-control";
import { WorkspaceFileExplorer } from "@/components/console/workspace-file-explorer";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { applySummaryActivity, emptySummary, mergeActivities } from "@/lib/agent-activity";
import { consoleCopy, constraintModeLabel } from "@/lib/console-i18n";
import {
  type DeduplicatedDelivery,
  type DeliveryFileEntry,
  formatDeliverySize,
  groupDeliveriesByRevision,
} from "@/lib/delivery-list";
import { useLocale } from "@/lib/locale";
import {
  type Activity,
  type ActivitySummary,
  addExplorationGoal,
  type Exploration,
  type ExplorationGraph,
  getExploration,
  getExplorationActivitySummary,
  getExplorationGraph,
  resizeExploration,
  runtimeFetch,
  setExplorationTurbo,
} from "@/lib/runtime-api";

import { EvidenceDetails, GoalCheckLabel } from "./acceptance";
import { ExecutionHistory, tasksURL, type UnifiedTask } from "./execution-history";
import { InterruptReviews } from "./interrupt-reviews";
import { showExternalAgents } from "./m4-ui";
import { NativeJobs } from "./native-jobs";
import { PauseMetrics, PauseReport } from "./pause-report";
import { PriceComparison } from "./price-comparison";
import { Sessions } from "./sessions";
import { field, TaskControls, TaskStatus } from "./task-controls";

function useTask(id: number, project: string) {
  const [task, setTask] = useState<Exploration>();
  const [graph, setGraph] = useState<ExplorationGraph>();
  const [live, setLive] = useState<Activity[]>([]);
  const [summary, setSummary] = useState<ActivitySummary>(emptySummary);
  const [modelDefaults, setModelDefaults] = useState<Record<string, string>>({});
  const [reportVersion, setReportVersion] = useState(0);
  const [online, setOnline] = useState(false);
  const [plannerPhase, setPlannerPhase] = useState("idle");
  const [mainRunning, setMainRunning] = useState(false);
  const [error, setError] = useState("");
  const serial = useRef(0);
  const reload = useCallback(async () => {
    const n = ++serial.current;
    try {
      const [item, graph] = await Promise.all([getExploration(id), getExplorationGraph(id)]);
      if (n !== serial.current) return;
      if (String(item.project_id) !== project) throw new Error("project_mismatch");
      setTask(item);
      setGraph({ ...graph, nodes: graph.nodes ?? [], edges: graph.edges ?? [], constraints: graph.constraints ?? [] });
      setError("");
    } catch (e) {
      if (n === serial.current) setError(String(e));
    }
  }, [id, project]);
  useEffect(() => {
    void reload();
    return () => {
      serial.current++;
    };
  }, [reload]);
  const ready = !!task;
  useEffect(() => {
    setLive([]);
    setSummary(emptySummary);
    if (!ready) return;
    const seen = new Set<number>();
    let buffer: Activity[] = [];
    let timer: number | undefined;
    let refresh: number | undefined;
    let retryTimer: number | undefined;
    let closed = false;
    let source: EventSource | undefined;
    function schedule() {
      if (refresh === undefined)
        refresh = window.setTimeout(() => {
          refresh = undefined;
          void reload();
        }, 160);
    }
    async function connect() {
      try {
        const snap = await getExplorationActivitySummary(id);
        if (closed) return;
        setSummary({ ...emptySummary, ...snap, todos: snap.todos ?? {} });
        source = new EventSource(`/api/v1/explorations/${id}/events?after=${snap.last_id}`, {
          withCredentials: true,
        });
        function refreshReport() {
          if (!closed) setReportVersion((prev) => prev + 1);
        }
        source.onopen = () => {
          setOnline(true);
          refreshReport();
        };
        source.addEventListener("pause_report_changed", refreshReport);
        source.onerror = () => setOnline(false);
        source.addEventListener("model_defaults", (event) => setModelDefaults(JSON.parse(event.data)));
        source.addEventListener("activity", (event) => {
          const activity = JSON.parse(event.data) as Activity;
          if (seen.has(activity.id) && !activity.notice_version) return;
          if (activity.notice_version) refreshReport();
          seen.add(activity.id);
          buffer.push(activity);
          if (timer === undefined)
            timer = window.setTimeout(() => {
              const batch = buffer;
              buffer = [];
              timer = undefined;
              setLive((prev) =>
                batch.some((a) => a.notice_version) ? mergeActivities(prev, batch) : prev.concat(batch),
              );
              setSummary((prev) => batch.reduce(applySummaryActivity, prev));
              if (batch.some((a) => a.kind === "tool_result" || a.kind === "result")) schedule();
            }, 60);
        });
        source.addEventListener("status", (event) => {
          const status = JSON.parse(event.data);
          if (status.status === "deleted") {
            source?.close();
            window.history.replaceState(null, "", `/tasks/?project=${project}`);
            return;
          }
          if (typeof status.running === "boolean") setMainRunning(status.running);
          if (typeof status.planner_phase === "string") setPlannerPhase(status.planner_phase);
          schedule();
        });
      } catch {
        if (!closed) {
          retryTimer = window.setTimeout(connect, 3000);
        }
      }
    }
    void connect();
    return () => {
      closed = true;
      source?.close();
      window.clearTimeout(timer);
      window.clearTimeout(refresh);
      window.clearTimeout(retryTimer);
    };
  }, [id, project, ready, reload]);
  return {
    task,
    graph,
    live,
    summary,
    modelDefaults,
    mainRunning,
    plannerPhase,
    reload,
    online,
    error,
    reportVersion,
    setReportVersion,
  };
}

export function TaskDetail({ id, project }: { id: number; project: string }) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const copy = consoleCopy[locale];
  const {
    task,
    graph,
    live,
    summary,
    modelDefaults,
    mainRunning,
    plannerPhase,
    reload,
    online,
    error,
    reportVersion,
    setReportVersion,
  } = useTask(id, project);
  const params = useSearchParams();
  const base = `/tasks/?project=${project}`;
  const [history, setHistory] = useState<UnifiedTask>();
  const [historyError, setHistoryError] = useState("");
  async function showHistory() {
    setHistoryError("");
    try {
      const list = await runtimeFetch<{ tasks: UnifiedTask[] }>(tasksURL(project), { cache: "no-store" });
      const root = params.get("root") || String(id);
      const item = list.tasks.find(
        (x) => x.kind === "react" && (x.key === "react:" + root || x.latest_execution?.exploration_id === id),
      );
      if (item) {
        setHistory(item);
        return;
      }
    } catch {
      setHistoryError(t("读取失败，请重试", "Unable to load. Retry."));
      return;
    }
    setHistoryError(t("未找到该任务的持续运行记录", "No continuity record found for this task"));
  }
  const tabs = [
    ["sessions", t("会话", "Sessions"), MessagesSquare],
    ["overview", t("概览", "Overview"), LayoutDashboard],
    ["graph", t("探索图", "Graph"), GitBranch],
    ["memory", t("记忆", "Memory"), BookOpen],
    ["files", t("文件", "Files"), Files],
    ["intercept", t("审批", "Approvals"), ShieldCheck],
    ["sandbox", copy.tasks.tabSandbox, Terminal],
  ] as const;
  const current = tabs.find((x) => x[0] === params.get("tab"))?.[0] ?? "sessions";
  const pending = Object.values(graph?.approval_states ?? {}).filter((s) => s === "pending").length;

  const [imports, setImports] = useState(0);
  const [session, setSession] = useState("mainagent");
  const [goal, setGoal] = useState("");
  const [busy, setBusy] = useState(false);
  const [turboBusy, setTurboBusy] = useState(false);
  const [workerError, setWorkerError] = useState("");
  const [goalError, setGoalError] = useState("");
  const [previewFile, setPreviewFile] = useState<DeduplicatedDelivery | null>(null);
  const overviewGoals = graph?.nodes.filter((n) => n.kind === "goal") ?? [];
  const pagedGoals = usePagedItems(overviewGoals, `${id}-${overviewGoals.length}`);
  const pagedConstraints = usePagedItems(graph?.constraints ?? [], `${id}-${graph?.constraints.length ?? 0}`);
  // Tabs share a static route. Keep the selected worker mounted in TaskDetail
  // while updating the query without a server navigation.
  const changeTab = (v: string) => window.history.replaceState(null, "", `${base}&id=${id}&tab=${v}`);
  const top = <BackButton href={base}>{t("返回任务列表", "Back to tasks")}</BackButton>;
  if (!task || !graph)
    return (
      <div className="space-y-4">
        {top}
        <p>{error || copy.loading}</p>
        {error && <Button onClick={() => void reload()}>{copy.refresh}</Button>}
      </div>
    );
  const goals = graph.nodes.filter((n) => n.kind === "goal");
  const evidenceSources = new Map(graph.edges.filter((e) => e.rel === "yields").map((e) => [e.dst_id, e.src_id]));
  const proofs = new Map(graph.nodes.filter((n) => n.kind === "fact" && n.state === "confirmed").map((n) => [n.id, n]));
  const deliveryGroups = groupDeliveriesByRevision(graph.deliveries, task.revision ?? 1);
  const renderDeliveryRow = (file: DeduplicatedDelivery, nested = false) => {
    const sizeLabel = formatDeliverySize(file.size_bytes);
    const deliveredAt = file.created_at ? new Date(file.created_at).toLocaleString(locale) : "";
    const goalIds = file.goals.map((g) => `#${g.id}`).join("、");
    const goalTitle = file.goals.map((g) => (g.summary ? `#${g.id} ${g.summary}` : `#${g.id}`)).join("\n");
    const singleGoal = file.goals.length === 1 ? file.goals[0] : undefined;
    const downloadHref = deliveryDownloadUrl(id, file);
    return (
      <div
        className={`flex flex-wrap items-center justify-between gap-2 ${nested ? "px-2.5 py-2" : "px-3 py-2.5"} text-xs`}
      >
        <div className="min-w-0 flex-1 space-y-0.5">
          <div className="flex flex-wrap items-center gap-2">
            <a
              className="wrap-anywhere inline-flex items-center gap-1.5 font-medium text-foreground text-sm hover:underline"
              download
              href={downloadHref}
              title={file.sha256}
            >
              <Download className="size-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />
              <span>{file.name}</span>
            </a>
            {file.versionIndex != null && (
              <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground">
                v{file.versionIndex}
              </span>
            )}
            {sizeLabel && <span className="text-muted-foreground">{sizeLabel}</span>}
          </div>
          <p className="truncate text-muted-foreground" title={goalTitle}>
            {singleGoal
              ? `${t("目标", "Goal")} #${singleGoal.id}${singleGoal.summary ? ` · ${singleGoal.summary}` : ""}`
              : `${t("关联", "Linked to")} ${file.goals.length} ${t("个目标", "goals")}：${goalIds}`}
          </p>
        </div>
        <div className="flex shrink-0 flex-wrap items-center justify-end gap-2 text-muted-foreground">
          {deliveredAt ? (
            <time dateTime={file.created_at} title={file.created_at}>
              {t("交付于", "Delivered")} {deliveredAt}
            </time>
          ) : (
            <span>{t("交付时间未记录", "Time unavailable")}</span>
          )}
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-7 gap-1 px-2 text-xs"
            onClick={() => setPreviewFile(file)}
          >
            <Eye className="size-3.5" />
            <span>{t("预览", "Preview")}</span>
          </Button>
          <a
            download
            href={downloadHref}
            className="inline-flex h-7 items-center gap-1 rounded-md border bg-background px-2 text-foreground text-xs hover:bg-muted"
            title={t("下载交付快照", "Download delivery snapshot")}
          >
            <Download className="size-3.5" />
            <span>{t("下载", "Download")}</span>
          </a>
          <PublishDeliveryButton project={project} taskId={id} file={file} />
        </div>
      </div>
    );
  };
  const renderDeliveryList = (items: DeliveryFileEntry[]) => (
    <ul className="divide-y divide-border/70 overflow-hidden rounded-lg border border-background/70 bg-background/75 dark:border-white/10 dark:bg-background/40">
      {items.map((file) => (
        <li key={`${file.name}-${file.sha256}-${file.fact_id}`}>
          {renderDeliveryRow(file)}
          {file.olderVersions.length > 0 && (
            <details className="group/older border-border/50 border-t bg-muted/30 px-3 py-1.5 text-xs">
              <summary className="flex cursor-pointer list-none items-center gap-1.5 text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
                <ChevronRight className="size-3 shrink-0 transition-transform group-open/older:rotate-90" />
                <span>
                  {t(
                    `另有 ${file.olderVersions.length} 个早期版本（内容不同）`,
                    `${file.olderVersions.length} older distinct ${file.olderVersions.length === 1 ? "version" : "versions"}`,
                  )}
                </span>
              </summary>
              <div className="mt-1.5 divide-y divide-border/50 rounded-md border border-border/50 bg-background/60">
                {file.olderVersions.map((older) => (
                  <div key={`${older.goal_id}-${older.fact_id}`}>{renderDeliveryRow(older, true)}</div>
                ))}
              </div>
            </details>
          )}
        </li>
      ))}
    </ul>
  );
  return (
    <div className="min-w-0 space-y-3">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 basis-full items-center gap-2 md:flex-1">
          {top}
          <span className="h-4 w-px shrink-0 bg-border" aria-hidden="true" />
          <span className="font-mono text-muted-foreground text-xs">#{id}</span>
          {(task.execution_count ?? 0) > 1 && task.run_ordinal ? (
            <Badge variant="outline">{t(`重复任务第 ${task.run_ordinal} 轮`, `Repeat run ${task.run_ordinal}`)}</Badge>
          ) : null}
          <h1 className="truncate font-semibold text-sm" title={task.goal}>
            {task.goal}
          </h1>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="outline" onClick={showHistory}>
            {t("持续运行与历史", "Continuity & history")}
          </Button>
          {historyError && <span role="alert">{historyError}</span>}
          {history && (
            <ExecutionHistory
              task={history}
              project={project}
              onClose={() => setHistory(undefined)}
              onRefresh={() => void showHistory()}
            />
          )}
          {task.turbo_mode && (
            <Badge
              variant="secondary"
              className="gap-1 bg-amber-100 text-amber-900 dark:bg-amber-950 dark:text-amber-200"
              title={t("Turbo 模式已开启", "Turbo mode enabled")}
            >
              <Zap className="size-3" />
              Turbo
            </Badge>
          )}
          <TaskStatus task={task} />
          <span className="text-muted-foreground text-xs">
            {task.met}/{task.goals} {t("目标", "goals")} · {task.running}/{task.max_workers} {copy.tasks.worker}
          </span>
          <TaskControls task={task} reload={reload} />
          <DeleteResource task={task} onDeleted={() => window.history.replaceState(null, "", base)} />
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={copy.refresh}
            onClick={() => {
              setReportVersion((n) => n + 1);
              void reload();
            }}
          >
            <RefreshCw />
          </Button>
        </div>
      </header>
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
      {task.status === "paused" && task.id === id && (
        <PauseReport key={id} task={task} version={reportVersion} onReview={() => changeTab("intercept")} />
      )}
      <Tabs value={current} onValueChange={changeTab} className="min-w-0 gap-4">
        <div className="flex items-center justify-between gap-3 border-b">
          <div className="min-w-0 overflow-x-auto pb-1">
            <TabsList variant="line">
              {tabs.map(([key, title, Icon]) => (
                <TabsTrigger className="px-3" key={key} value={key}>
                  <Icon />
                  {title}
                  {key === "intercept" && pending > 0 ? ` (${pending})` : ""}
                </TabsTrigger>
              ))}
            </TabsList>
          </div>
          <span className="hidden shrink-0 items-center gap-1.5 text-muted-foreground text-xs sm:flex">
            <span className={`size-1.5 rounded-full${online ? "bg-emerald-500" : "bg-amber-500"}`} />
            {online ? t("实时", "Live") : t("连接中", "Connecting")} · {t("轮次", "Round")} {task.round_no}
            {(task.execution_count ?? 0) > 1 && task.run_ordinal
              ? ` · ${t(`重复任务第 ${task.run_ordinal} 轮`, `Repeat run ${task.run_ordinal}`)}`
              : ""}
          </span>
        </div>
        <TabsContent value="sessions" className="min-w-0">
          <Sessions
            task={task}
            graph={graph}
            live={live}
            summary={summary}
            modelDefaults={modelDefaults}
            running={mainRunning}
            plannerPhase={plannerPhase}
            online={online}
            reload={reload}
            session={session}
            select={setSession}
          />
        </TabsContent>
        <TabsContent value="overview" className="space-y-4">
          <PauseMetrics key={id} task={task} version={reportVersion} onReview={() => changeTab("intercept")} />
          <ModuleCard
            collapsible
            tone="sky"
            title={t("任务信息", "Task information")}
            actions={
              ["open", "paused"].includes(task.status) ? (
                <form
                  key={task.max_workers}
                  className="flex items-center gap-2"
                  onSubmit={async (event) => {
                    event.preventDefault();
                    const limit = Number(new FormData(event.currentTarget).get("limit"));
                    setWorkerError("");
                    setBusy(true);
                    try {
                      await resizeExploration(id, limit);
                      await reload();
                    } catch (e) {
                      setWorkerError(String(e));
                    } finally {
                      setBusy(false);
                    }
                  }}
                >
                  <label htmlFor="concurrency" className="text-xs">
                    {copy.tasks.workerLimit}
                  </label>
                  <Input
                    id="concurrency"
                    name="limit"
                    required
                    className="h-8 w-20"
                    type="number"
                    min={1}
                    max={16}
                    defaultValue={task.max_workers}
                  />
                  <Button variant="outline" size="sm" type="submit" disabled={busy}>
                    {t("应用", "Apply")}
                  </Button>
                </form>
              ) : undefined
            }
          >
            {workerError && (
              <p className="text-destructive" role="alert">
                {workerError}
              </p>
            )}
            <ModuleBlock title={t("目标与描述", "Goal and description")}>
              <ClampContent>
                <p className="wrap-anywhere whitespace-pre-wrap">{task.goal}</p>
              </ClampContent>
              {task.description && (
                <ClampContent>
                  <p className="wrap-anywhere whitespace-pre-wrap text-muted-foreground">{task.description}</p>
                </ClampContent>
              )}
              <DependencyList items={task.dependencies} />
            </ModuleBlock>
            <ModuleBlock title={t("运行参数", "Runtime")}>
              <div className="flex flex-wrap items-center gap-4 text-muted-foreground text-xs">
                <span>
                  {t("创建于", "Created")} {new Date(task.created_at).toLocaleString(locale)}
                </span>
                <span>
                  {t("截止时间", "Deadline")}{" "}
                  {task.deadline_unix
                    ? new Date(task.deadline_unix * 1000).toLocaleString(locale)
                    : t("不限时", "None")}
                </span>
                <span>Token {summary.tokens.toLocaleString()}</span>
                <span>
                  {t("修订", "Revision")} {task.revision ?? 1}
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <Zap className={task.turbo_mode ? "size-3.5 text-amber-600 dark:text-amber-400" : "size-3.5"} />
                  <span>
                    {t("Turbo 模式：", "Turbo mode: ")}
                    <strong className={task.turbo_mode ? "text-amber-700 dark:text-amber-300" : "text-foreground"}>
                      {task.turbo_mode ? t("已开启", "Enabled") : t("未开启", "Off")}
                    </strong>
                  </span>
                </span>
                {task.restricted_writes && (
                  <Badge variant="secondary">{t("限制交易写入", "Trading writes restricted")}</Badge>
                )}
                {(!task.restricted_writes || task.turbo_mode) && ["open", "paused"].includes(task.status) && (
                  <Button
                    type="button"
                    size="sm"
                    variant={task.turbo_mode ? "outline" : "secondary"}
                    className="h-7 gap-1 px-2 text-xs"
                    disabled={turboBusy}
                    onClick={async () => {
                      const next = !task.turbo_mode;
                      const noTradeTools =
                        Array.isArray(task.enabled_trade_tools) && task.enabled_trade_tools.length === 0;
                      const policyBlocked = task.trade_writes_block_reason === "read_only_directive";
                      if (
                        next &&
                        !window.confirm(
                          policyBlocked
                            ? t(
                                "确认开启 Turbo 模式？注意：当前任务的目标或描述命中了只读/禁止交易策略，Worker 的交易写工具仍会被拦截。请修改任务文案避免无条件禁止表述，或新建实盘交易任务。",
                                "Enable Turbo mode? Warning: this task's goal or description matches a read-only/no-trading policy, so Worker trading write tools will remain blocked until the wording is updated or a new trading task is created.",
                              )
                            : noTradeTools
                              ? t(
                                  "确认开启 Turbo 模式？注意：当前 Worker 尚未启用任何交易写工具（polymarket_trade / kalshi_trade / wdk_trade / wdk_wallet），开启后仍无法执行下单或链上授权，请先前往系统设置启用。",
                                  "Enable Turbo mode? Warning: no trading write tools are currently enabled for Worker (polymarket_trade / kalshi_trade / wdk_trade / wdk_wallet). Orders and on-chain approvals will remain blocked until enabled in Settings.",
                                )
                              : t(
                                  "确认开启 Turbo 模式？开启后，在已勾选对应工具权限的前提下，Worker 可直接执行 Tether WDK、Polymarket、Kalshi 的交易操作而无需逐笔人工审批。",
                                  "Enable Turbo mode? Workers will be allowed to execute authorized Tether WDK, Polymarket, and Kalshi trades autonomously without per-trade approval.",
                                ),
                        )
                      ) {
                        return;
                      }
                      setWorkerError("");
                      setTurboBusy(true);
                      try {
                        await setExplorationTurbo(id, next);
                        await reload();
                      } catch (e) {
                        setWorkerError(String(e));
                      } finally {
                        setTurboBusy(false);
                      }
                    }}
                  >
                    <Zap className="size-3.5" />
                    {task.turbo_mode ? t("关闭 Turbo", "Disable Turbo") : t("开启 Turbo", "Enable Turbo")}
                  </Button>
                )}
              </div>
              {task.turbo_mode && task.trade_writes_block_reason === "read_only_directive" && (
                <div className="mt-3 flex items-start gap-2 rounded-lg border border-amber-400/70 bg-amber-100/70 p-3 text-amber-950 text-xs dark:border-amber-500/40 dark:bg-amber-500/15 dark:text-amber-100">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400" />
                  <p>
                    {t(
                      "已开启 Turbo 模式，但当前任务的目标或描述命中了只读/禁止交易策略（read_only_directive），Worker 的交易写工具已被拦截。请检查任务文案，或新建实盘交易任务。",
                      "Turbo mode is enabled, but this task's goal or description matches a read-only/no-trading policy (read_only_directive), so Worker trading write tools are blocked. Review the task wording or create a new trading task.",
                    )}
                  </p>
                </div>
              )}
              {task.turbo_mode && Array.isArray(task.enabled_trade_tools) && task.enabled_trade_tools.length === 0 && (
                <div className="mt-3 flex items-start gap-2 rounded-lg border border-amber-400/70 bg-amber-100/70 p-3 text-amber-950 text-xs dark:border-amber-500/40 dark:bg-amber-500/15 dark:text-amber-100">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400" />
                  <div className="space-y-1">
                    <p>
                      {t(
                        "已开启 Turbo 模式，但当前 Worker 未启用任何交易写工具（polymarket_trade / kalshi_trade / wdk_trade / wdk_wallet），无法执行下单或链上授权。",
                        "Turbo mode is enabled, but no trading write tools are active for Worker (polymarket_trade / kalshi_trade / wdk_trade / wdk_wallet). Orders and on-chain approvals cannot execute.",
                      )}
                    </p>
                    <Link href="/settings" className="font-medium underline underline-offset-2">
                      {t("前往系统设置启用 Worker 交易工具", "Open Settings to enable Worker trading tools")}
                    </Link>
                  </div>
                </div>
              )}
            </ModuleBlock>
          </ModuleCard>
          {task.handoff && (
            <ModuleCard
              collapsible
              tone="teal"
              title={t("跨轮交接状态", "Continuity handoff")}
              actions={
                task.handoff.goal_fulfilled ? (
                  <Badge className="bg-emerald-600 text-white">{t("终极目标已达成", "Goal fulfilled")}</Badge>
                ) : (
                  <Badge variant="outline">{t("可持续推进", "Ongoing")}</Badge>
                )
              }
            >
              <ModuleBlock title={t("累计进展", "Progress summary")}>
                <ClampContent>
                  <p className="wrap-anywhere whitespace-pre-wrap">{task.handoff.progress_summary}</p>
                </ClampContent>
              </ModuleBlock>
              {task.handoff.next_actions && (
                <ModuleBlock title={t("下一轮跟进事项", "Next actions")}>
                  <ClampContent>
                    <p className="wrap-anywhere whitespace-pre-wrap">{task.handoff.next_actions}</p>
                  </ClampContent>
                </ModuleBlock>
              )}
              {task.handoff.persistent_state && Object.keys(task.handoff.persistent_state).length > 0 && (
                <ModuleBlock title={t("持久化状态账本", "Persistent state")}>
                  <ClampContent collapsedClassName="max-h-40">
                    <pre className="overflow-auto rounded-md bg-muted/60 p-3 text-xs">
                      {JSON.stringify(task.handoff.persistent_state, null, 2)}
                    </pre>
                  </ClampContent>
                </ModuleBlock>
              )}
            </ModuleCard>
          )}
          {showExternalAgents && (
            <ModuleCard tone="amber" title={t("核对与试点", "Checks and pilots")}>
              <PriceComparison
                key={`${id}-${task.revision}`}
                id={id}
                revision={task.revision ?? 1}
                active={task.status === "open"}
              />
              <NativeJobs
                key={`native-${id}-${task.revision}`}
                id={id}
                revision={task.revision ?? 1}
                active={task.status === "open"}
                openFiles={() => changeTab("files")}
              />
            </ModuleCard>
          )}
          {(deliveryGroups.length > 0 || !!task.summary) && (
            <ModuleCard collapsible tone="emerald" title={t("交付与摘要", "Deliveries and summary")}>
              {task.summary && (
                <ModuleBlock title={t("任务摘要", "Task summary")}>
                  <ClampContent>
                    <div className="rounded-lg border border-background/70 bg-background/75 px-4 py-2 dark:border-white/10 dark:bg-background/40">
                      <Markdown text={task.summary} className="mx-0 max-w-none" />
                    </div>
                  </ClampContent>
                </ModuleBlock>
              )}
              {deliveryGroups.length > 0 && (
                <ModuleBlock title={t("交付快照", "Delivery snapshots")}>
                  <div className="space-y-3">
                    {deliveryGroups.map((group) =>
                      group.isLatest ? (
                        <div key={group.revision} className="space-y-1.5">
                          <div className="flex flex-wrap items-center gap-2 text-muted-foreground text-xs">
                            <span className="font-medium text-foreground">
                              {deliveryGroups.length > 1
                                ? `${t("当前修订", "Current revision")} R${group.revision}`
                                : `R${group.revision}`}
                            </span>
                            <span>
                              · {group.items.length} {t("份交付", group.items.length === 1 ? "delivery" : "deliveries")}
                            </span>
                            {group.latestAt && (
                              <span>
                                · {t("最新交付于", "Latest")} {new Date(group.latestAt).toLocaleString(locale)}
                              </span>
                            )}
                          </div>
                          {renderDeliveryList(group.items)}
                        </div>
                      ) : (
                        <details
                          key={group.revision}
                          className="group rounded-lg border border-background/70 bg-background/60 p-2.5 dark:border-white/10 dark:bg-background/30"
                        >
                          <summary className="flex cursor-pointer list-none items-center gap-2 text-muted-foreground text-xs [&::-webkit-details-marker]:hidden">
                            <ChevronRight className="size-3.5 shrink-0 transition-transform group-open:rotate-90" />
                            <span className="font-medium text-foreground">
                              {t("历史修订", "Past revision")} R{group.revision}
                            </span>
                            <span>
                              · {group.items.length} {t("份交付", group.items.length === 1 ? "delivery" : "deliveries")}
                            </span>
                            {group.latestAt && (
                              <span>
                                · {t("最新交付于", "Latest")} {new Date(group.latestAt).toLocaleString(locale)}
                              </span>
                            )}
                          </summary>
                          <div className="mt-2.5">{renderDeliveryList(group.items)}</div>
                        </details>
                      ),
                    )}
                  </div>
                </ModuleBlock>
              )}
            </ModuleCard>
          )}
          <ModuleCard
            collapsible
            tone="teal"
            title={
              <>
                {t("目标与证据", "Goals and evidence")} · {task.met}/{task.goals}
              </>
            }
          >
            {!goals.length && <p className="text-muted-foreground text-xs">{copy.emptyState}</p>}
            {pagedGoals.items.map((n) => {
              const resolution = field(n, "resolution");
              const evidence = graph.edges
                .filter((e) => e.dst_id === n.id && e.rel === "proves")
                .map((e) => proofs.get(e.src_id))
                .filter((f) => f !== undefined);
              return (
                <details
                  key={n.id}
                  className="group rounded-lg border border-background/70 bg-background/75 p-3 dark:border-white/10 dark:bg-background/40"
                >
                  <summary className="flex cursor-pointer list-none items-start gap-2 [&::-webkit-details-marker]:hidden">
                    {n.state === "met" ? (
                      <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-emerald-600" />
                    ) : (
                      <Circle className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
                    )}
                    <span className="wrap-anywhere line-clamp-3 min-w-0 flex-1 group-open:line-clamp-none">
                      #{n.id} {field(n)} <GoalCheckLabel state={graph.goal_checks?.[n.id]} />
                    </span>
                    <ChevronRight className="mt-0.5 size-4 shrink-0 text-muted-foreground group-open:rotate-90" />
                  </summary>
                  <div className="wrap-anywhere mt-2 ml-6 space-y-2 text-xs">
                    <EvidenceDetails task={id} node={n} reload={reload} />
                    {resolution && <p className="text-muted-foreground">{resolution}</p>}
                    {!resolution && !evidence.length && (
                      <p className="text-muted-foreground">{t("暂无证据", "No evidence yet")}</p>
                    )}
                    {evidence.map((f) => (
                      <div key={f.id} className="rounded-md bg-muted/60 p-2">
                        <p className="mb-1 text-muted-foreground">
                          {field(f, "review_result") === "passed"
                            ? t("独立复核通过", "Independent review passed")
                            : (f.payload as { receipts?: unknown[] })?.receipts?.length
                              ? t("已关联回执", "Linked receipts")
                              : t("Agent 说明", "Agent report")}
                          {evidenceSources.has(f.id) && ` · ${t("工作项", "Intent")} #${evidenceSources.get(f.id)}`}
                        </p>
                        {f.attempt_id ? (
                          <p>
                            {t("执行尝试", "Attempt")} #{f.attempt_id}
                          </p>
                        ) : (
                          <p>{t("历史证据", "Legacy evidence")}</p>
                        )}
                        #{f.id} · {field(f)}
                        <ClampContent collapsedClassName="max-h-24">
                          <p className="mt-1 whitespace-pre-wrap">{field(f, "evidence") || field(f, "detail")}</p>
                        </ClampContent>
                        <EvidenceDetails task={id} node={f} reload={reload} />
                      </div>
                    ))}
                  </div>
                </details>
              );
            })}
            <ListPager
              page={pagedGoals.page}
              pages={pagedGoals.pages}
              total={pagedGoals.total}
              onPage={pagedGoals.setPage}
            />
            {task.status === "open" && (
              <ModuleBlock title={t("追加目标", "Add a goal")}>
                <form
                  className="flex gap-2"
                  onSubmit={async (e) => {
                    e.preventDefault();
                    if (!goal.trim() || busy) return;
                    setBusy(true);
                    setGoalError("");
                    try {
                      await addExplorationGoal(id, goal.trim());
                      setGoal("");
                      await reload();
                    } catch (e) {
                      setGoalError(String(e));
                    } finally {
                      setBusy(false);
                    }
                  }}
                >
                  <Input
                    className="min-w-0 flex-1"
                    maxLength={3000}
                    aria-label={t("追加目标", "Add a goal")}
                    placeholder={t("补充可验证的交付目标", "Add a verifiable goal")}
                    value={goal}
                    onChange={(e) => setGoal(e.target.value)}
                  />
                  <Button type="submit" disabled={!goal.trim() || busy}>
                    <Plus />
                    {t("新增目标", "Add goal")}
                  </Button>
                </form>
              </ModuleBlock>
            )}
            {goalError && (
              <p role="alert" className="text-destructive">
                {goalError}
              </p>
            )}
          </ModuleCard>
          <ModuleCard collapsible tone="rose" title={copy.tasks.constraintsTitle}>
            {!graph.constraints.length && <p className="text-muted-foreground text-xs">{copy.emptyState}</p>}
            {pagedConstraints.items.map((c) => (
              <div
                key={c.id}
                className="wrap-anywhere rounded-lg border border-background/70 bg-background/75 px-3 py-2 dark:border-white/10 dark:bg-background/40"
              >
                <ClampContent collapsedClassName="max-h-16">
                  <p>
                    {constraintModeLabel(locale, c.mode)} · {c.rule}
                  </p>
                </ClampContent>
              </div>
            ))}
            <ListPager
              page={pagedConstraints.page}
              pages={pagedConstraints.pages}
              total={pagedConstraints.total}
              onPage={pagedConstraints.setPage}
            />
          </ModuleCard>
        </TabsContent>
        <TabsContent value="graph">
          <ModuleCard tone="indigo" title={t("探索图", "Exploration graph")}>
            <ExplorationGraphView
              explorationId={id}
              graph={graph}
              onReload={reload}
              readOnly={task.status !== "open"}
              onSelect={(n) => {
                setSession(String(n));
                changeTab("sessions");
              }}
            />
          </ModuleCard>
        </TabsContent>
        <TabsContent value="memory">
          <DomainKnowledge
            project={project}
            task={id}
            finished={["achieved", "failed", "cancelled"].includes(task.status)}
          />
        </TabsContent>
        <TabsContent value="files" className="space-y-4">
          <ModuleCard
            tone="sky"
            title={t("任务工作区", "Task workspace")}
            description={t(
              "仅当前任务可见的私有工作区。领域成果库中的文件已默认对本任务只读可见（/library），无需手动引用；可在此编辑产物并手工「发布到成果库」使其对领域内所有任务共享可读。",
              "Private workspace visible only to this task. Domain library files are already readable by default (/library); edit outputs here and publish selected files to the domain library when ready to share.",
            )}
          >
            <WorkspaceFileExplorer
              imports={imports}
              task={task}
              onImported={() => {
                setImports((n) => n + 1);
                void reload();
              }}
              project={project}
              mode="exploration"
              targetId={id}
            />
          </ModuleCard>
        </TabsContent>
        <TabsContent value="intercept" className="space-y-4">
          <ApprovalFocus task={id} />
          <InterruptReviews key={id} task={task} version={reportVersion} />
          <ModuleCard tone="amber" title={t("待处理审批", "Pending approvals")}>
            <PendingApprovals key={id} task={id} project={project} onChanged={reload} />
          </ModuleCard>
          <ModuleCard tone="slate" title={t("审批记录", "Approval history")}>
            <ApprovalHistory key={id} task={id} project={project} onChanged={reload} />
          </ModuleCard>
        </TabsContent>
        <TabsContent value="sandbox">
          <ModuleCard tone="teal" title={copy.tasks.tabSandbox}>
            <TaskSandboxControl taskId={id} />
          </ModuleCard>
        </TabsContent>
      </Tabs>
      <DeliveryPreviewDialog
        open={previewFile !== null}
        onOpenChange={(open) => {
          if (!open) setPreviewFile(null);
        }}
        taskId={id}
        file={previewFile}
      />
    </div>
  );
}
