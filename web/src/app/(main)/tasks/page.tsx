"use client";

import { type FormEvent, Fragment, Suspense, useCallback, useEffect, useRef, useState } from "react";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";

import {
  AlertTriangle,
  ArrowUpDown,
  ChevronRight,
  HardDrive,
  ListChecks,
  MessageSquare,
  Plus,
  RefreshCw,
  Search,
  Zap,
} from "lucide-react";

import { CadenceFields } from "@/components/console/cadence-fields";
import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import { DeleteExecution, DeleteResource } from "@/components/console/delete-resource";
import { TaskFilePicker, taskUploadError, useTaskAttachments } from "@/components/console/task-attachments";
import { choices, DependencyPicker, dependencyError, type Selected } from "@/components/console/task-dependencies";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Textarea } from "@/components/ui/textarea";
import type { Cadence } from "@/lib/cadence";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import {
  type Exploration,
  getWorkerTradeTools,
  listExplorations,
  runtimeFetch,
  runtimeMutate,
} from "@/lib/runtime-api";
import { createTaskWithFiles } from "@/lib/task-files";

import { ExtensionPicker } from "../settings/domain-extensions";
import { AcceptanceFields, acceptanceFrom } from "./acceptance";
import type { TriggerConfig } from "./automation";
import { type Execution, tasksURL, type UnifiedTask } from "./execution-history";
import { stateLabel, TaskControls, TaskStatus } from "./task-controls";
import { TaskDetail } from "./task-detail";

function childTaskNumber(rootId: string, run: Execution) {
  if (run.exploration_id && String(run.exploration_id) !== rootId) return `#${run.exploration_id}`;
  return `#${rootId}-${run.ordinal}`;
}

function formatWorkspaceSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

function workspaceSizeLabel(bytes: number | undefined): string {
  if (bytes == null || !Number.isFinite(bytes) || bytes < 0) return "—";
  return formatWorkspaceSize(bytes);
}

function TaskIndex({ project }: { project: string }) {
  const { eventTick, projects } = useConsoleContext();
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const router = useRouter();
  const [items, setItems] = useState<UnifiedTask[] | null>(null);
  const [ordinary, setOrdinary] = useState(new Map<number, Exploration>());
  const [childRuns, setChildRuns] = useState(new Map<string, Execution[]>());
  const [collapsed, setCollapsed] = useState(new Set<string>());
  const [restricted, setRestricted] = useState(false);
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState("");
  const [sort, setSort] = useState<"created_at" | "updated_at">("created_at");
  const [desc, setDesc] = useState(true);
  const [creating, setCreating] = useState(false);
  const [enableContinuity, setEnableContinuity] = useState(false);
  const [contKind, setContKind] = useState<"continuous" | "schedule" | "event">("continuous");
  const [contCadence, setContCadence] = useState<Cadence>({ weekday: 1, at: "09:00" });
  const [contWorkspaceMode, setContWorkspaceMode] = useState<"in_place" | "clean">("in_place");
  const [contCarryover, setContCarryover] = useState(true);
  const [contActivateNow, setContActivateNow] = useState(true);
  const { files: attachments, change: setAttachments, error: invalid } = useTaskAttachments();
  const [deps, setDeps] = useState<Selected[]>([]);
  const [saving, setSaving] = useState(false);
  const [turboMode, setTurboMode] = useState(false);
  const [workerTradeTools, setWorkerTradeTools] = useState<string[] | null>(null);
  const [error, setError] = useState("");
  const [formError, setFormError] = useState("");
  const [usageBusy, setUsageBusy] = useState(false);
  useEffect(() => {
    if (!turboMode || !project) {
      setWorkerTradeTools(null);
      return;
    }
    let cancelled = false;
    void getWorkerTradeTools(project)
      .then((res) => {
        if (!cancelled) setWorkerTradeTools(res.enabled_trade_tools ?? []);
      })
      .catch(() => {
        if (!cancelled) setWorkerTradeTools(null);
      });
    return () => {
      cancelled = true;
    };
  }, [turboMode, project]);
  const serial = useRef(0);
  const reload = useCallback(async () => {
    const n = ++serial.current;
    try {
      const [result, explorations] = await Promise.all([
        runtimeFetch<{ tasks: UnifiedTask[] }>(tasksURL(project), { cache: "no-store" }),
        listExplorations(project),
      ]);
      const tasks = result.tasks ?? [];
      const nested = await Promise.all(
        tasks
          .filter((task) => task.execution_count > 1)
          .map(async (task) => {
            try {
              const payload = await runtimeFetch<{ executions: Execution[] }>(
                `${tasksURL(project)}/${encodeURIComponent(task.key)}/executions`,
                { cache: "no-store" },
              );
              return [task.key, payload.executions ?? []] as const;
            } catch {
              return [task.key, [] as Execution[]] as const;
            }
          }),
      );
      if (serial.current === n) {
        setItems(tasks);
        setOrdinary(new Map(explorations.map((item) => [item.id, item])));
        setChildRuns(new Map(nested));
        setError("");
      }
    } catch (e) {
      if (serial.current === n) setError(String(e));
    }
  }, [project]);
  const updateWorkspaceUsage = useCallback(async () => {
    if (usageBusy) return;
    setUsageBusy(true);
    try {
      await runtimeMutate(`${tasksURL(project)}/workspace-usage`, {});
      await reload();
    } catch (e) {
      setError(String(e));
    } finally {
      setUsageBusy(false);
    }
  }, [project, reload, usageBusy]);
  // biome-ignore lint/correctness/useExhaustiveDependencies: refresh on server events
  useEffect(() => {
    void reload();
    return () => {
      serial.current++;
    };
  }, [reload, eventTick]);
  const rows = (items ?? []).map((task) => {
    const id = task.latest_execution?.exploration_id;
    const exp = id ? ordinary.get(id) : undefined;
    return {
      task,
      exp,
      created_at: task.created_at,
      updated_at: exp?.updated_at || task.latest_execution?.started_at || task.created_at,
    };
  });
  const needle = query.trim().toLowerCase();
  const matchesRun = (
    task: UnifiedTask,
    exp: Exploration | undefined,
    run: UnifiedTask["latest_execution"] | Execution | undefined,
  ) => {
    const text = [
      task.key,
      task.title,
      "#" + task.key.split(":")[1],
      exp?.goal,
      exp?.description,
      task.triggers.map((tr) => tr.type).join(" "),
      run?.turbo_mode ? "turbo" : "",
      run?.restricted_writes ? "限制写入 restricted writes" : "",
      run && "ordinal" in run ? `第${run.ordinal}轮 run ${run.ordinal}` : "",
      run && "exploration_id" in run && run.exploration_id ? "#" + run.exploration_id : "",
      run && "ordinal" in run ? `#${task.key.split(":")[1]}-${run.ordinal}` : "",
    ]
      .join(" ")
      .toLowerCase();
    return (!filter || (exp?.status ?? run?.status ?? "waiting") === filter) && text.includes(needle);
  };
  const visible = rows
    .filter(({ task, exp }) => {
      if (matchesRun(task, exp, task.latest_execution)) return true;
      return (childRuns.get(task.key) ?? []).some((run) =>
        matchesRun(task, run.exploration_id ? ordinary.get(run.exploration_id) : undefined, run),
      );
    })
    .sort((a, b) => (Date.parse(a[sort]) - Date.parse(b[sort])) * (desc ? -1 : 1));
  const href = (id: number) => `/tasks/?project=${project}&id=${id}`;
  const toggleChildren = (key: string) =>
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  // biome-ignore lint/correctness/useExhaustiveDependencies: expand collapsed parents when search matches a child run
  useEffect(() => {
    if (!needle && !filter) return;
    setCollapsed((prev) => {
      let changed = false;
      const next = new Set(prev);
      for (const task of items ?? []) {
        if (task.execution_count <= 1 || !next.has(task.key)) continue;
        const matched = (childRuns.get(task.key) ?? []).some((run) =>
          matchesRun(task, run.exploration_id ? ordinary.get(run.exploration_id) : undefined, run),
        );
        if (matched) {
          next.delete(task.key);
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [needle, filter, items, childRuns, ordinary]);
  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    const data = new FormData(form);
    const goal = String(data.get("goal")).trim();
    if (!goal || saving || invalid) return;
    setSaving(true);
    setFormError("");
    try {
      const minutes = Number(data.get("minutes"));
      const workers = Number(data.get("workers"));
      const triggers: TriggerConfig[] = [];
      if (enableContinuity) {
        const picker = form.elements.namedItem("extension_id");
        const topic = picker instanceof HTMLSelectElement ? picker.selectedOptions[0]?.dataset.topic : undefined;
        const contCalls = Number(data.get("cont_calls") || 80);
        const contTokens = Number(data.get("cont_tokens") || 500000);
        const contMinutes = Number(data.get("cont_minutes") || 60);
        const tz =
          String(data.get("cont_timezone") ?? "").trim() || Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
        triggers.push({
          kind: contKind,
          extension_id: contKind === "event" ? Number(data.get("extension_id")) : undefined,
          topic: contKind === "event" ? topic : undefined,
          min_seconds: contKind === "event" ? Number(data.get("min_seconds") || 60) : undefined,
          cooldown_seconds: contKind === "continuous" ? Number(data.get("cooldown_seconds") || 60) : undefined,
          max_runs: contKind === "continuous" ? Number(data.get("max_runs") || 0) : undefined,
          workspace_mode: contWorkspaceMode,
          extra_instructions: String(data.get("cont_extra_instructions") ?? "").trim() || undefined,
          interval: contKind === "schedule" && "unit" in contCadence ? contCadence : undefined,
          schedule:
            contKind === "schedule"
              ? {
                  timezone: tz,
                  at: "weekday" in contCadence ? contCadence.at : "",
                  weekdays: "weekday" in contCadence ? [contCadence.weekday] : [],
                  window_minutes: 60,
                  misfire: "latest",
                }
              : undefined,
          limits: {
            calls: contCalls,
            tokens: contTokens,
            micros: 0,
            minutes: contMinutes,
            workers: Math.min(Math.max(workers || 2, 1), 16),
            concurrent: 1,
          },
          carryover: contCarryover,
          turbo_mode: !restricted && turboMode,
        });
      }
      const exp = await createTaskWithFiles(
        {
          project_id: Number(project),
          dependencies: choices(deps),
          goal,
          description: String(data.get("description")).trim(),
          max_workers: workers,
          deadline_unix: minutes ? Math.floor(Date.now() / 1000) + minutes * 60 : 0,
          auto_start: true,
          turbo_mode: turboMode,
          restricted_writes: restricted,
          acceptance: acceptanceFrom(data),
          ...(triggers.length ? { triggers, enable_triggers: contActivateNow } : {}),
        },
        attachments,
      );
      setCreating(false);
      window.history.pushState(null, "", href(exp.id));
    } catch (e) {
      setFormError(
        dependencyError(e, locale === "zh") || (attachments.length ? taskUploadError(e, locale) : String(e)),
      );
    } finally {
      setSaving(false);
    }
  }
  return (
    <div className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="flex items-center gap-2 text-xl font-semibold">
          <ListChecks className="size-5" />
          {t("任务管理", "Tasks")}
          <span className="text-sm font-normal text-muted-foreground">{items?.length}</span>
        </h1>
        <div className="flex flex-wrap gap-2">
          <Button
            size="sm"
            variant="outline"
            onClick={() => router.push(`/chat/?project=${encodeURIComponent(project)}&agent=auto`)}
          >
            <MessageSquare />
            {t("对话规划 (@auto)", "Plan with @auto")}
          </Button>
          <Button size="sm" variant="outline" onClick={() => void reload()}>
            <RefreshCw />
            {consoleCopy[locale].refresh}
          </Button>
          <Button size="sm" variant="outline" disabled={usageBusy} onClick={() => void updateWorkspaceUsage()}>
            <HardDrive />
            {usageBusy ? t("正在更新占用", "Updating usage") : t("更新占用", "Update usage")}
          </Button>
          <Button
            size="sm"
            onClick={() => {
              setAttachments([]);
              setDeps([]);
              setTurboMode(false);
              setRestricted(false);
              setEnableContinuity(false);
              setContKind("continuous");
              setContCadence({ weekday: 1, at: "09:00" });
              setContWorkspaceMode("in_place");
              setContCarryover(true);
              setContActivateNow(true);
              setCreating(true);
              setFormError("");
            }}
          >
            <Plus />
            {t("新建任务", "New task")}
          </Button>
        </div>
      </header>
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative w-full sm:max-w-xs">
          <Search className="absolute left-2.5 top-2.5 size-4 text-muted-foreground" />
          <Input
            className="pl-8"
            type="search"
            aria-label={t("搜索任务", "Search tasks")}
            placeholder={t("搜索任务编号、目标或描述", "Search ID, goal or description")}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </div>
        <select
          aria-label={t("状态", "Status")}
          className="h-9 rounded-md border bg-background px-3 text-sm"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        >
          <option value="">{t("全部状态", "All states")}</option>
          {[
            ...new Set([
              "open",
              "paused",
              "achieved",
              "cancelled",
              "failed",
              ...rows.map(({ task }) => task.latest_execution?.status || "waiting"),
              ...[...childRuns.values()].flatMap((runs) =>
                runs.map(
                  (run) => (run.exploration_id ? ordinary.get(run.exploration_id)?.status : undefined) || run.status,
                ),
              ),
            ]),
          ].map((k) => (
            <option key={k} value={k}>
              {stateLabel(k, locale)}
            </option>
          ))}
        </select>
        <Button size="sm" variant="ghost" onClick={() => setDesc(!desc)}>
          <ArrowUpDown />
          {desc ? t("最新优先", "Newest") : t("最早优先", "Oldest")}
        </Button>
        <span className="ml-auto text-xs text-muted-foreground">
          {visible.length} / {items?.length ?? 0}
        </span>
      </div>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      <div className="overflow-hidden rounded-lg border bg-card">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="bg-muted/50 whitespace-nowrap text-xs text-muted-foreground">
              <tr className="[&>th]:px-2 [&>th]:py-3 [&>th]:font-medium xl:[&>th]:px-3">
                <th className="hidden w-1 whitespace-nowrap sm:table-cell">{t("编号", "ID")}</th>
                <th>{t("任务目标", "Task goal")}</th>
                <th>{t("状态", "Status")}</th>
                <th className="hidden md:table-cell">{t("目标进度", "Goals")}</th>
                <th className="hidden lg:table-cell">{t("执行中", "In flight")}</th>
                <th className="hidden sm:table-cell">{t("轮次", "Rounds")}</th>
                <th className="hidden whitespace-nowrap sm:table-cell">{t("工作区", "Workspace")}</th>
                <th className="hidden lg:table-cell">
                  <button
                    type="button"
                    className="flex items-center gap-1"
                    onClick={() => setSort(sort === "created_at" ? "updated_at" : "created_at")}
                  >
                    {sort === "created_at" ? t("创建时间", "Created") : t("更新时间", "Updated")}
                    <ArrowUpDown className="size-3" />
                  </button>
                </th>
                <th className="text-right">{t("操作", "Actions")}</th>
              </tr>
            </thead>
            <tbody>
              {visible.map((row) => {
                const { task, exp } = row;
                const latest = task.latest_execution;
                const rootId = task.key.split(":")[1];
                const rootExp = ordinary.get(Number(rootId));
                const latestExpId = latest?.exploration_id;
                const target = latestExpId
                  ? `/tasks/?project=${project}&id=${latestExpId}&root=${rootId}`
                  : `/tasks/?project=${project}&id=${rootId}`;
                const id = rootId;
                const autoTriggers = task.triggers.filter((item) => item.type !== "manual");
                const activeAuto = autoTriggers.find((item) => item.enabled);
                const triggerTypeLabel: Record<string, string> = {
                  continuous: t("自动接续", "Auto-follow-up"),
                  schedule: t("定时", "Scheduled"),
                  event: t("事件", "Event"),
                };
                const schedule = task.triggers?.find((item) => item.enabled && item.next_at);
                const runs = childRuns.get(task.key) ?? [];
                const hasChildren = task.execution_count > 1;
                const open = hasChildren && !collapsed.has(task.key);
                const childRows = [...runs].sort((a, b) => b.ordinal - a.ordinal);
                return (
                  <Fragment key={task.key}>
                    <tr className="border-t hover:bg-muted/30 [&>td]:px-2 [&>td]:py-3 xl:[&>td]:px-3">
                      <td className="hidden sm:table-cell">
                        <div className="flex items-center gap-1">
                          {hasChildren ? (
                            <button
                              type="button"
                              className="inline-flex size-6 shrink-0 items-center justify-center rounded-md hover:bg-muted"
                              aria-expanded={open}
                              aria-label={
                                open ? t("收起子任务", "Collapse subtasks") : t("展开子任务", "Expand subtasks")
                              }
                              onClick={() => toggleChildren(task.key)}
                            >
                              <ChevronRight className={`size-4 transition-transform ${open ? "rotate-90" : ""}`} />
                            </button>
                          ) : (
                            <span className="inline-block size-6 shrink-0" aria-hidden="true" />
                          )}
                          <Link className="font-mono text-sm font-medium text-primary hover:underline" href={target}>
                            #{id}
                          </Link>
                        </div>
                      </td>
                      <td className="w-full max-w-0 min-w-32 xl:min-w-44">
                        <div className="flex items-start gap-1">
                          {hasChildren ? (
                            <button
                              type="button"
                              className="mt-0.5 inline-flex size-6 shrink-0 items-center justify-center rounded-md hover:bg-muted sm:hidden"
                              aria-expanded={open}
                              aria-label={
                                open ? t("收起子任务", "Collapse subtasks") : t("展开子任务", "Expand subtasks")
                              }
                              onClick={() => toggleChildren(task.key)}
                            >
                              <ChevronRight className={`size-4 transition-transform ${open ? "rotate-90" : ""}`} />
                            </button>
                          ) : null}
                          <div className="min-w-0 flex-1">
                            <Link className="block hover:underline" href={target}>
                              <span className="mr-2 text-xs font-medium text-primary sm:hidden">#{id}</span>
                              {activeAuto ? (
                                <Badge variant="secondary" className="mr-1 mb-1">
                                  {t("持续运行", "Continuous")} · {triggerTypeLabel[activeAuto.type] ?? activeAuto.type}
                                </Badge>
                              ) : autoTriggers.length > 0 ? (
                                <Badge variant="outline" className="mr-1 mb-1">
                                  {t("持续已暂停", "Continuity paused")}
                                </Badge>
                              ) : null}
                              {latest?.turbo_mode && (
                                <Badge
                                  variant="secondary"
                                  className="mr-1 mb-1 gap-1 bg-amber-100 text-amber-900 dark:bg-amber-950 dark:text-amber-200"
                                >
                                  <Zap className="size-3" />
                                  Turbo
                                </Badge>
                              )}
                              {latest?.restricted_writes && (
                                <Badge variant="secondary">{t("限制写入", "Restricted writes")}</Badge>
                              )}
                              <div className="line-clamp-2 wrap-anywhere font-medium">{exp?.goal || task.title}</div>
                              {exp?.description && (
                                <div className="mt-1 truncate text-xs text-muted-foreground">{exp.description}</div>
                              )}
                              {schedule?.next_at && (
                                <div className="mt-1 truncate text-xs text-muted-foreground">
                                  {t("下次执行", "Next run")} · {new Date(schedule.next_at).toLocaleString(locale)}
                                </div>
                              )}
                              <div className="text-muted-foreground mt-1 text-xs tabular-nums sm:hidden">
                                {t("工作区", "Workspace")} · {workspaceSizeLabel(task.workspace_bytes)}
                              </div>
                            </Link>
                            {hasChildren && (
                              <div className="mt-1 text-xs text-muted-foreground">
                                {t(`${task.execution_count} 轮执行`, `${task.execution_count} runs`)}
                                {latestExpId && String(latestExpId) !== rootId
                                  ? ` · ${t(`最新 #${latestExpId}`, `Latest #${latestExpId}`)}`
                                  : ""}
                              </div>
                            )}
                            {!hasChildren && latestExpId && String(latestExpId) !== rootId && (
                              <span className="text-xs text-muted-foreground">
                                {t(`最新 #${latestExpId}`, `Latest #${latestExpId}`)}
                              </span>
                            )}
                          </div>
                        </div>
                      </td>
                      <td>
                        {exp ? (
                          <TaskStatus task={exp} stacked />
                        ) : (
                          <Badge variant="outline">{stateLabel(latest?.status || "waiting", locale)}</Badge>
                        )}
                      </td>
                      <td className="hidden md:table-cell">
                        {exp ? (
                          <div className="flex items-center gap-2 text-xs tabular-nums">
                            <progress className="h-1.5 w-14 accent-emerald-600" max={exp.goals || 1} value={exp.met} />
                            {exp.met}/{exp.goals}
                          </div>
                        ) : (
                          "—"
                        )}
                      </td>
                      <td className="hidden whitespace-nowrap lg:table-cell">
                        {exp ? `${exp.running} / ${exp.max_workers}` : "—"}
                      </td>
                      <td className="hidden tabular-nums sm:table-cell">{exp?.round_no ?? "—"}</td>
                      <td
                        className="text-muted-foreground hidden whitespace-nowrap text-xs tabular-nums sm:table-cell"
                        title={t("任务工作区占用", "Task workspace size")}
                      >
                        {workspaceSizeLabel(task.workspace_bytes)}
                      </td>
                      <td className="hidden whitespace-nowrap text-xs text-muted-foreground lg:table-cell">
                        {new Date(row[sort]).toLocaleString(locale, {
                          month: "short",
                          day: "numeric",
                          hour: "2-digit",
                          minute: "2-digit",
                        })}
                      </td>
                      <td>
                        <div className="flex items-center justify-end gap-1 whitespace-nowrap">
                          {exp && <TaskControls task={exp} reload={reload} compact />}
                          {rootExp && <DeleteResource compact task={rootExp} onDeleted={() => void reload()} />}
                          <Link
                            href={target}
                            className="inline-flex h-8 items-center rounded-md px-1 text-xs hover:bg-muted"
                          >
                            {t("详情", "Open")}
                            <ChevronRight className="size-4" />
                          </Link>
                        </div>
                      </td>
                    </tr>
                    {open &&
                      (childRows.length
                        ? childRows.map((run) => {
                            const childId = run.exploration_id;
                            const independent = !!childId && String(childId) !== rootId;
                            const liveRoot = ordinary.get(Number(rootId));
                            const archivedInPlace =
                              !!childId &&
                              String(childId) === rootId &&
                              (liveRoot ? run.revision !== liveRoot.revision : run.key.includes(":r"));
                            const childExp = independent && childId ? ordinary.get(childId) : undefined;
                            const childNumber = childTaskNumber(rootId, run);
                            const childTarget = childId
                              ? `/tasks/?project=${project}&id=${childId}&root=${rootId}`
                              : target;
                            const childTime = childExp?.updated_at || run.started_at;
                            return (
                              <tr
                                key={run.key}
                                className="border-t bg-muted/20 hover:bg-muted/40 [&>td]:px-2 [&>td]:py-2.5 xl:[&>td]:px-3"
                              >
                                <td className="hidden sm:table-cell">
                                  <div className="flex items-center gap-1 pl-6">
                                    <span className="inline-block size-6 shrink-0" aria-hidden="true" />
                                    {childId ? (
                                      <Link
                                        className="font-mono text-sm font-medium text-primary hover:underline"
                                        href={childTarget}
                                      >
                                        {childNumber}
                                      </Link>
                                    ) : (
                                      <span className="font-mono text-sm text-muted-foreground">—</span>
                                    )}
                                  </div>
                                </td>
                                <td className="w-full max-w-0 min-w-32 xl:min-w-44">
                                  <div className="pl-6 sm:pl-7">
                                    <Link className="block hover:underline" href={childTarget}>
                                      <span className="mr-2 text-xs font-medium text-primary sm:hidden">
                                        {childId ? childNumber : "—"}
                                      </span>
                                      <Badge variant="outline" className="mr-1 mb-1">
                                        {t(`第 ${run.ordinal} 轮`, `Run ${run.ordinal}`)}
                                      </Badge>
                                      {run.turbo_mode && (
                                        <Badge
                                          variant="secondary"
                                          className="mr-1 mb-1 gap-1 bg-amber-100 text-amber-900 dark:bg-amber-950 dark:text-amber-200"
                                        >
                                          <Zap className="size-3" />
                                          Turbo
                                        </Badge>
                                      )}
                                      {run.restricted_writes && (
                                        <Badge variant="secondary">{t("限制写入", "Restricted writes")}</Badge>
                                      )}
                                      <div className="line-clamp-2 wrap-anywhere font-medium">
                                        {childExp?.goal || task.title}
                                      </div>
                                      {childExp?.description && (
                                        <div className="mt-1 truncate text-xs text-muted-foreground">
                                          {childExp.description}
                                        </div>
                                      )}
                                      {run.trigger_reason && (
                                        <div className="mt-1 truncate text-xs text-muted-foreground">
                                          {run.trigger_reason}
                                        </div>
                                      )}
                                      <div className="text-muted-foreground mt-1 text-xs tabular-nums sm:hidden">
                                        {t("工作区", "Workspace")} · {workspaceSizeLabel(run.workspace_bytes)}
                                      </div>
                                    </Link>
                                  </div>
                                </td>
                                <td>
                                  {childExp ? (
                                    <TaskStatus task={childExp} stacked />
                                  ) : (
                                    <Badge variant="outline">{stateLabel(run.status || "waiting", locale)}</Badge>
                                  )}
                                </td>
                                <td className="hidden md:table-cell">
                                  {childExp ? (
                                    <div className="flex items-center gap-2 text-xs tabular-nums">
                                      <progress
                                        className="h-1.5 w-14 accent-emerald-600"
                                        max={childExp.goals || 1}
                                        value={childExp.met}
                                      />
                                      {childExp.met}/{childExp.goals}
                                    </div>
                                  ) : (
                                    "—"
                                  )}
                                </td>
                                <td className="hidden whitespace-nowrap lg:table-cell">
                                  {childExp ? `${childExp.running} / ${childExp.max_workers}` : "—"}
                                </td>
                                <td className="hidden tabular-nums sm:table-cell">{childExp?.round_no ?? "—"}</td>
                                <td
                                  className="text-muted-foreground hidden whitespace-nowrap text-xs tabular-nums sm:table-cell"
                                  title={t("任务工作区占用", "Task workspace size")}
                                >
                                  {workspaceSizeLabel(run.workspace_bytes)}
                                </td>
                                <td className="hidden whitespace-nowrap text-xs text-muted-foreground lg:table-cell">
                                  {new Date(childTime).toLocaleString(locale, {
                                    month: "short",
                                    day: "numeric",
                                    hour: "2-digit",
                                    minute: "2-digit",
                                  })}
                                </td>
                                <td>
                                  <div className="flex items-center justify-end gap-1 whitespace-nowrap">
                                    {childExp && <TaskControls task={childExp} reload={reload} compact />}
                                    {childExp && (
                                      <DeleteResource compact task={childExp} onDeleted={() => void reload()} />
                                    )}
                                    {!childExp && (archivedInPlace || run.status === "archived") && (
                                      <DeleteExecution
                                        compact
                                        project={project}
                                        taskKey={task.key}
                                        executionKey={run.key}
                                        label={childNumber}
                                        running={run.status === "open"}
                                        onDeleted={() => void reload()}
                                      />
                                    )}
                                    <Link
                                      href={childTarget}
                                      className="inline-flex h-8 items-center rounded-md px-1 text-xs hover:bg-muted"
                                    >
                                      {t("详情", "Open")}
                                      <ChevronRight className="size-4" />
                                    </Link>
                                  </div>
                                </td>
                              </tr>
                            );
                          })
                        : [
                            <tr key={`${task.key}-loading`} className="border-t bg-muted/20 [&>td]:px-2 [&>td]:py-2.5">
                              <td colSpan={9} className="pl-10 text-xs text-muted-foreground">
                                {childRuns.has(task.key)
                                  ? t("暂无子任务记录", "No subtask records")
                                  : t("正在加载子任务…", "Loading subtasks…")}
                              </td>
                            </tr>,
                          ])}
                  </Fragment>
                );
              })}
            </tbody>
          </table>
        </div>
        {!visible.length && (
          <div className="flex flex-col items-center gap-3 py-16 text-sm text-muted-foreground">
            <ListChecks className="size-8" />
            {!items && !error
              ? consoleCopy[locale].loading
              : items?.length
                ? t("没有匹配的任务", "No matching tasks")
                : t("领域中暂无任务", "No tasks in this domain")}
          </div>
        )}
      </div>
      <Sheet
        open={creating}
        onOpenChange={(v) => {
          if (!saving) setCreating(v);
        }}
      >
        <SheetContent className="w-full! gap-0 overflow-hidden sm:max-w-xl!">
          <SheetHeader className="shrink-0 border-b p-5">
            <SheetTitle>{t("新建任务", "New task")}</SheetTitle>
            <SheetDescription>{projects.find((p) => String(p.id) === project)?.name}</SheetDescription>
          </SheetHeader>
          <form className="flex min-h-0 flex-1 flex-col" onSubmit={create}>
            <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-5 py-2">
              <label htmlFor="task-description" className="grid gap-2">
                {t("描述", "Description")}
                <Textarea
                  id="task-description"
                  name="description"
                  rows={4}
                  placeholder={t("任务背景、输入资料和执行限制", "Context, inputs and constraints")}
                />
              </label>
              <label htmlFor="task-goal" className="grid gap-2">
                {t("目标", "Goal")}
                <Textarea
                  required
                  id="task-goal"
                  name="goal"
                  rows={5}
                  placeholder={consoleCopy[locale].tasks.newGoalPlaceholder}
                />
              </label>
              <DependencyPicker project={project} value={deps} onChange={setDeps} disabled={saving} />
              <label className="flex cursor-pointer items-start gap-3 rounded-lg border p-3 text-sm">
                <input
                  type="checkbox"
                  name="restricted_writes"
                  className="mt-1 size-4"
                  disabled={saving}
                  checked={restricted}
                  onChange={(ev) => {
                    setRestricted(ev.target.checked);
                    if (ev.target.checked) setTurboMode(false);
                  }}
                />
                <span className="space-y-1">
                  <span className="font-medium">{t("限制写入", "Restrict writes")}</span>
                  <span className="block text-xs text-muted-foreground">
                    {t("禁止本次执行使用交易工具提交写操作。", "Block trading tool writes for this execution.")}
                  </span>
                </span>
              </label>
              <label className="flex cursor-pointer items-start gap-3 rounded-lg border border-amber-300/70 bg-amber-50/60 p-3 text-sm dark:border-amber-500/30 dark:bg-amber-500/10">
                <input
                  type="checkbox"
                  name="turbo_mode"
                  className="mt-1 size-4 accent-amber-600"
                  checked={turboMode}
                  disabled={saving || restricted}
                  onChange={(e) => setTurboMode(e.target.checked)}
                />
                <span className="space-y-1">
                  <span className="flex items-center gap-1.5 font-medium text-amber-950 dark:text-amber-100">
                    <Zap className="size-4 text-amber-600 dark:text-amber-400" />
                    {t("Turbo 模式（自主交易 / 套利）", "Turbo mode (autonomous trading)")}
                  </span>
                  <span className="block text-muted-foreground text-xs leading-relaxed">
                    {t(
                      "开启后，智能体可在任务授权范围内使用已启用的交易工具，无需逐笔人工审批。撤销权限后会阻止后续写操作。",
                      "Agents can use enabled trading tools within the task’s authorization without per-trade approval. Revoking permission blocks subsequent writes.",
                    )}
                  </span>
                </span>
              </label>
              {turboMode && workerTradeTools !== null && workerTradeTools.length === 0 && (
                <div className="flex items-start gap-2 rounded-lg border border-amber-400/70 bg-amber-100/70 p-3 text-amber-950 text-xs dark:border-amber-500/40 dark:bg-amber-500/15 dark:text-amber-100">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400" />
                  <div className="space-y-1">
                    <p>
                      {t(
                        "当前领域下 Worker 未启用任何交易写工具（polymarket_trade / kalshi_trade / wdk_trade / wdk_wallet）。开启 Turbo 后仍无法执行下单或链上授权。",
                        "No trading write tools (polymarket_trade / kalshi_trade / wdk_trade / wdk_wallet) are currently enabled for Worker in this domain. Turbo mode cannot execute orders or on-chain approvals without them.",
                      )}
                    </p>
                    <Link href="/settings" className="font-medium underline underline-offset-2">
                      {t("前往系统设置 → Worker 工具配置启用", "Open Settings → Worker tool config")}
                    </Link>
                  </div>
                </div>
              )}
              {turboMode && workerTradeTools !== null && workerTradeTools.length > 0 && (
                <p className="text-muted-foreground text-xs">
                  {t("当前 Worker 已启用的交易写工具：", "Enabled Worker trading tools: ")}
                  <span className="font-mono">{workerTradeTools.join(", ")}</span>
                </p>
              )}
              <AcceptanceFields />
              <TaskFilePicker
                error={invalid}
                files={attachments}
                busy={saving}
                change={(files) => {
                  setFormError("");
                  setAttachments(files);
                }}
              />
              <div className="grid grid-cols-2 gap-4">
                <label htmlFor="task-workers" className="grid gap-2">
                  {consoleCopy[locale].tasks.workerLimit}
                  <Input type="number" id="task-workers" name="workers" required defaultValue={3} min={1} max={16} />
                </label>
                <label htmlFor="task-minutes" className="grid gap-2">
                  {t("超时（分钟）", "Timeout (minutes)")}
                  <Input
                    type="number"
                    id="task-minutes"
                    name="minutes"
                    min={0}
                    max={525600}
                    placeholder={t("不限时", "No limit")}
                  />
                </label>
              </div>
              <div className="space-y-3 rounded-lg border p-3 text-sm">
                <label className="flex cursor-pointer items-start gap-3">
                  <input
                    type="checkbox"
                    className="mt-1 size-4"
                    disabled={saving}
                    checked={enableContinuity}
                    onChange={(e) => setEnableContinuity(e.target.checked)}
                  />
                  <span className="space-y-0.5">
                    <span className="font-medium">
                      {t("持续运行与跨轮延续（可选）", "Continuous execution & handoff (optional)")}
                    </span>
                    <span className="block text-xs text-muted-foreground">
                      {t(
                        "适用于长期目标跟踪、套利追求、持续渗透测试等。创建后可在任务详情的「持续运行与历史」中随时修改。",
                        "For long-term tracking, arbitrage pursuit, ongoing pentesting, etc. Editable later from Continuity & history on the task detail page.",
                      )}
                    </span>
                  </span>
                </label>
                {enableContinuity && (
                  <div className="space-y-3 border-t pt-3">
                    <label htmlFor="cont-kind" className="grid gap-1">
                      {t("持续驱动方式", "Continuation mode")}
                      <select
                        id="cont-kind"
                        className="h-9 rounded-md border bg-background px-2 text-sm"
                        value={contKind}
                        onChange={(e) => setContKind(e.target.value as "continuous" | "schedule" | "event")}
                      >
                        <option value="continuous">
                          {t("自动接续（上轮完成后自动推进下一轮）", "Continuous auto-follow-up")}
                        </option>
                        <option value="schedule">{t("定时周期（每周 / 天 / 小时）", "Scheduled cadence")}</option>
                        <option value="event">
                          {t("外部事件触发（监控器 / MCP 事件）", "External event trigger")}
                        </option>
                      </select>
                    </label>
                    {contKind === "continuous" && (
                      <div className="grid grid-cols-2 gap-3">
                        <label htmlFor="cont-cooldown" className="grid gap-1">
                          {t("冷却间隔（秒）", "Cooldown (seconds)")}
                          <Input
                            id="cont-cooldown"
                            name="cooldown_seconds"
                            type="number"
                            min={0}
                            max={86400}
                            defaultValue={60}
                          />
                        </label>
                        <label htmlFor="cont-max-runs" className="grid gap-1">
                          {t("最大轮次（0 不限）", "Max runs (0 = unlimited)")}
                          <Input
                            id="cont-max-runs"
                            name="max_runs"
                            type="number"
                            min={0}
                            max={10000}
                            defaultValue={0}
                          />
                        </label>
                      </div>
                    )}
                    {contKind === "schedule" && (
                      <>
                        <CadenceFields
                          value={contCadence}
                          onChange={(next) => {
                            if (next) setContCadence(next);
                          }}
                        />
                        <label htmlFor="cont-timezone" className="grid gap-1">
                          {t("时区", "Time zone")}
                          <Input
                            id="cont-timezone"
                            name="cont_timezone"
                            defaultValue={Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC"}
                          />
                        </label>
                      </>
                    )}
                    {contKind === "event" && (
                      <>
                        <ExtensionPicker project={project} />
                        <label htmlFor="cont-min-seconds" className="grid gap-1">
                          {t("最短触发间隔（秒）", "Minimum interval (seconds)")}
                          <Input
                            id="cont-min-seconds"
                            name="min_seconds"
                            type="number"
                            min={1}
                            max={86400}
                            defaultValue={60}
                          />
                        </label>
                      </>
                    )}
                    <label htmlFor="cont-workspace-mode" className="grid gap-1">
                      {t("工作区延续方式", "Workspace continuity")}
                      <select
                        id="cont-workspace-mode"
                        className="h-9 rounded-md border bg-background px-2 text-sm"
                        value={contWorkspaceMode}
                        onChange={(e) => setContWorkspaceMode(e.target.value as "in_place" | "clean")}
                      >
                        <option value="in_place">
                          {t(
                            "继承上一轮工作区，并分配新任务编号（推荐）",
                            "Inherit the previous workspace and assign a new task number (recommended)",
                          )}
                        </option>
                        <option value="clean">
                          {t("每轮新建独立任务与干净工作区", "New isolated task with clean workspace each run")}
                        </option>
                      </select>
                    </label>
                    <label className="flex items-center gap-2 text-xs">
                      <input
                        type="checkbox"
                        checked={contCarryover}
                        onChange={(e) => setContCarryover(e.target.checked)}
                      />
                      {t(
                        "延续上一轮结构化进度与待办状态（Handoff）",
                        "Carry over structured progress & next actions (Handoff)",
                      )}
                    </label>
                    <div className="grid grid-cols-3 gap-2">
                      <label htmlFor="cont-calls" className="grid gap-1 text-xs">
                        {t("单轮调用", "Calls/run")}
                        <Input id="cont-calls" name="cont_calls" type="number" min={0} max={10000} defaultValue={80} />
                      </label>
                      <label htmlFor="cont-tokens" className="grid gap-1 text-xs">
                        Tokens
                        <Input
                          id="cont-tokens"
                          name="cont_tokens"
                          type="number"
                          min={0}
                          max={1000000000}
                          defaultValue={500000}
                        />
                      </label>
                      <label htmlFor="cont-minutes" className="grid gap-1 text-xs">
                        {t("单轮分钟", "Min/run")}
                        <Input
                          id="cont-minutes"
                          name="cont_minutes"
                          type="number"
                          min={0}
                          max={10080}
                          defaultValue={60}
                        />
                      </label>
                    </div>
                    <label htmlFor="cont-extra" className="grid gap-1 text-xs">
                      {t("每轮补充指令（可选）", "Run instructions (optional)")}
                      <Textarea
                        id="cont-extra"
                        name="cont_extra_instructions"
                        rows={2}
                        maxLength={4000}
                        placeholder={t("后续轮次优先执行的指令", "Guidance passed to subsequent runs")}
                      />
                    </label>
                    <label className="flex items-center gap-2 text-xs">
                      <input
                        type="checkbox"
                        checked={contActivateNow}
                        onChange={(e) => setContActivateNow(e.target.checked)}
                      />
                      {t("创建后立即启用持续运行", "Enable continuous trigger immediately")}
                    </label>
                  </div>
                )}
              </div>
              {formError && (
                <p role="alert" className="text-destructive">
                  {formError}
                </p>
              )}
            </div>
            <div className="flex shrink-0 justify-end gap-2 border-t p-5">
              <Button type="button" variant="outline" disabled={saving} onClick={() => setCreating(false)}>
                {t("取消", "Cancel")}
              </Button>
              <Button disabled={saving || !!invalid}>
                {saving && attachments.length
                  ? t("正在上传并解析…", "Uploading attachments…")
                  : t("创建并启动", "Create and start")}
              </Button>
            </div>
          </form>
        </SheetContent>
      </Sheet>
    </div>
  );
}

function Tasks() {
  const { projectId } = useConsoleContext();
  const params = useSearchParams();
  const id = Number(params.get("id"));
  if (!projectId) return <EmptyDomain />;
  if (id > 0 && (!params.get("project") || params.get("project") === projectId))
    return <TaskDetail key={projectId + "-" + id} id={id} project={projectId} />;
  return <TaskIndex key={projectId} project={projectId} />;
}

export default function TasksPage() {
  return (
    <Suspense>
      <Tasks />
    </Suspense>
  );
}
