"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import Link from "next/link";
import { useSearchParams } from "next/navigation";

import {
  ArrowLeft,
  BookOpen,
  CheckCircle2,
  ChevronRight,
  Circle,
  Files,
  GitBranch,
  LayoutDashboard,
  MessagesSquare,
  Plus,
  RefreshCw,
  ShieldCheck,
  Terminal,
} from "lucide-react";

import { ApprovalFocus, ApprovalHistory } from "@/components/console/approval-records";
import { DeleteResource } from "@/components/console/delete-resource";
import { ListPager, ModuleBlock, ModuleCard, usePagedItems } from "@/components/console/detail-layout";
import { DomainKnowledge } from "@/components/console/domain-knowledge";
import { ArtifactLibrary } from "@/components/console/domain-library";
import { ExplorationGraphView } from "@/components/console/exploration-graph";
import { ResearchTaskPanel } from "@/components/console/research-continue";
import { DependencyList } from "@/components/console/task-dependencies";
import { TaskSandboxControl } from "@/components/console/task-sandbox-control";
import { WorkspaceFileExplorer } from "@/components/console/workspace-file-explorer";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { applySummaryActivity, emptySummary } from "@/lib/agent-activity";
import { consoleCopy, constraintModeLabel } from "@/lib/console-i18n";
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
} from "@/lib/runtime-api";

import { AcceptanceFields, acceptanceFrom, EvidenceDetails, ExecutionHistory, GoalCheckLabel } from "./acceptance";
import { showExternalAgents } from "./m4-ui";
import { NativeJobs } from "./native-jobs";
import { PriceComparison } from "./price-comparison";
import { Sessions } from "./sessions";
import { field, TaskControls, TaskStatus } from "./task-controls";

function useTask(id: number, project: string) {
  const [task, setTask] = useState<Exploration>();
  const [graph, setGraph] = useState<ExplorationGraph>();
  const [live, setLive] = useState<Activity[]>([]);
  const [summary, setSummary] = useState<ActivitySummary>(emptySummary);
  const [modelDefaults, setModelDefaults] = useState<Record<string, string>>({});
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
        source.onopen = () => setOnline(true);
        source.onerror = () => setOnline(false);
        source.addEventListener("model_defaults", (event) => setModelDefaults(JSON.parse(event.data)));
        source.addEventListener("activity", (event) => {
          const activity = JSON.parse(event.data) as Activity;
          if (seen.has(activity.id)) return;
          seen.add(activity.id);
          buffer.push(activity);
          if (timer === undefined)
            timer = window.setTimeout(() => {
              const batch = buffer;
              buffer = [];
              timer = undefined;
              setLive((prev) => prev.concat(batch));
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
  return { task, graph, live, summary, modelDefaults, mainRunning, plannerPhase, reload, online, error };
}

export function TaskDetail({ id, project }: { id: number; project: string }) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const copy = consoleCopy[locale];
  const { task, graph, live, summary, modelDefaults, mainRunning, plannerPhase, reload, online, error } = useTask(
    id,
    project,
  );
  const params = useSearchParams();
  const base = `/tasks/?project=${project}`;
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
  const [fileChanges, setFileChanges] = useState(0);
  const [session, setSession] = useState("mainagent");
  const [goal, setGoal] = useState("");
  const [busy, setBusy] = useState(false);
  const [workerError, setWorkerError] = useState("");
  const [goalError, setGoalError] = useState("");
  const overviewGoals = graph?.nodes.filter((n) => n.kind === "goal") ?? [];
  const pagedGoals = usePagedItems(overviewGoals, `${id}-${overviewGoals.length}`);
  const pagedConstraints = usePagedItems(graph?.constraints ?? [], `${id}-${graph?.constraints.length ?? 0}`);
  // Tabs share a static route. Keep the selected worker mounted in TaskDetail
  // while updating the query without a server navigation.
  const changeTab = (v: string) => window.history.replaceState(null, "", `${base}&id=${id}&tab=${v}`);
  const top = (
    <Link
      href={base}
      className="inline-flex shrink-0 items-center gap-1 text-muted-foreground text-sm hover:text-foreground"
    >
      <ArrowLeft className="size-4" />
      {t("任务列表", "Tasks")}
    </Link>
  );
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
  return (
    <div className="min-w-0 space-y-3">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 basis-full items-center gap-2 md:flex-1">
          {top}
          <span className="text-muted-foreground">/</span>
          <span className="font-mono text-muted-foreground text-xs">#{id}</span>
          <h1 className="truncate font-semibold text-sm" title={task.goal}>
            {task.goal}
          </h1>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <TaskStatus task={task} />
          <span className="text-muted-foreground text-xs">
            {task.met}/{task.goals} {t("目标", "goals")} · {task.running}/{task.max_workers} {copy.tasks.worker}
          </span>
          <TaskControls task={task} reload={reload} />
          <DeleteResource task={task} onDeleted={() => window.history.replaceState(null, "", base)} />
          <Button variant="ghost" size="icon-sm" aria-label={copy.refresh} onClick={() => void reload()}>
            <RefreshCw />
          </Button>
        </div>
      </header>
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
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
          <ModuleCard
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
              <p className="wrap-anywhere whitespace-pre-wrap">{task.goal}</p>
              {task.description && (
                <p className="wrap-anywhere whitespace-pre-wrap text-muted-foreground">{task.description}</p>
              )}
              <DependencyList items={task.dependencies} />
            </ModuleBlock>
            <ModuleBlock title={t("运行参数", "Runtime")}>
              <div className="flex flex-wrap gap-4 text-muted-foreground text-xs">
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
              </div>
            </ModuleBlock>
          </ModuleCard>
          <ModuleCard tone="indigo" title={t("修订与执行记录", "Revisions and execution")}>
            <ExecutionHistory key={id} task={id} />
          </ModuleCard>
          {!task.research_period && (
            <ModuleCard tone="amber" title={t("核对与试点", "Checks and pilots")}>
              <PriceComparison
                key={`${id}-${task.revision}`}
                id={id}
                revision={task.revision ?? 1}
                active={task.status === "open"}
              />
              {showExternalAgents && (
                <NativeJobs
                  key={`native-${id}-${task.revision}`}
                  id={id}
                  revision={task.revision ?? 1}
                  active={task.status === "open"}
                  openFiles={() => changeTab("files")}
                />
              )}
            </ModuleCard>
          )}
          {(!!graph.deliveries?.length || !!task.summary) && (
            <ModuleCard tone="emerald" title={t("交付与摘要", "Deliveries and summary")}>
              {graph.deliveries?.map((file) => (
                <a
                  key={`${file.goal_id}-${file.fact_id}`}
                  className="wrap-anywhere block text-sm underline"
                  download
                  href={`/api/v1/explorations/${id}/deliveries/${file.goal_id}/${file.fact_id}`}
                  title={file.sha256}
                >
                  {t("已验收快照", "Accepted snapshot")} · R{file.revision} · {file.name}
                </a>
              ))}
              {task.summary && <p className="wrap-anywhere whitespace-pre-wrap">{task.summary}</p>}
            </ModuleCard>
          )}
          <ResearchTaskPanel project={String(task.project_id)} task={id} />
          <ModuleCard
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
                    <span className="wrap-anywhere min-w-0 flex-1">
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
                        <p className="mt-1 whitespace-pre-wrap">{field(f, "evidence") || field(f, "detail")}</p>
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
                      const form = e.currentTarget;
                      await addExplorationGoal(id, goal.trim(), acceptanceFrom(new FormData(form)));
                      form.reset();
                      setGoal("");
                      await reload();
                    } catch (e) {
                      setGoalError(String(e));
                    } finally {
                      setBusy(false);
                    }
                  }}
                >
                  <div className="min-w-0 flex-1 space-y-2">
                    <Input
                      maxLength={3000}
                      placeholder={t("补充可验证的交付目标", "Add a verifiable goal")}
                      value={goal}
                      onChange={(e) => setGoal(e.target.value)}
                    />
                    <AcceptanceFields />
                  </div>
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
          <ModuleCard tone="rose" title={copy.tasks.constraintsTitle}>
            {!graph.constraints.length && <p className="text-muted-foreground text-xs">{copy.emptyState}</p>}
            {pagedConstraints.items.map((c) => (
              <p
                key={c.id}
                className="wrap-anywhere rounded-lg border border-background/70 bg-background/75 px-3 py-2 dark:border-white/10 dark:bg-background/40"
              >
                {constraintModeLabel(locale, c.mode)} · {c.rule}
              </p>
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
          <ModuleCard tone="violet" title={t("任务成果库", "Task library")}>
            <ArtifactLibrary
              embedded
              project={project}
              task={id}
              current={task}
              onChanged={reload}
              onImported={() => setImports((n) => n + 1)}
              fileChanges={fileChanges}
            />
          </ModuleCard>
          <ModuleCard tone="sky" title={t("任务工作区", "Task workspace")}>
            <WorkspaceFileExplorer
              imports={imports}
              task={task}
              onImported={() => {
                setImports((n) => n + 1);
                setFileChanges((n) => n + 1);
                void reload();
              }}
              onFilesChanged={() => setFileChanges((n) => n + 1)}
              project={project}
              mode="exploration"
              targetId={id}
            />
          </ModuleCard>
        </TabsContent>
        <TabsContent value="intercept" className="space-y-4">
          <ModuleCard tone="amber" title={t("待处理审批", "Pending approvals")}>
            <ApprovalFocus task={id} />
          </ModuleCard>
          <ModuleCard tone="slate" title={t("审批记录", "Approval history")}>
            <ApprovalHistory key={id} task={id} project={project} />
          </ModuleCard>
        </TabsContent>
        <TabsContent value="sandbox">
          <ModuleCard tone="teal" title={copy.tasks.tabSandbox}>
            <TaskSandboxControl taskId={id} />
          </ModuleCard>
        </TabsContent>
      </Tabs>
    </div>
  );
}
