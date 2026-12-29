"use client";

import { type FormEvent, Suspense, useCallback, useEffect, useRef, useState } from "react";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";

import { AlertTriangle, ArrowUpDown, ChevronRight, ListChecks, Plus, RefreshCw, Search, Zap } from "lucide-react";

import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import { DeleteResource } from "@/components/console/delete-resource";
import { TaskFilePicker, taskUploadError, useTaskAttachments } from "@/components/console/task-attachments";
import { choices, DependencyPicker, dependencyError, type Selected } from "@/components/console/task-dependencies";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Textarea } from "@/components/ui/textarea";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import { type Exploration, getWorkerTradeTools, listExplorations, runtimeFetch } from "@/lib/runtime-api";
import { createTaskWithFiles } from "@/lib/task-files";

import { ResearchCreator } from "../research/create";
import { AcceptanceFields, acceptanceFrom } from "./acceptance";
import { ExecutionHistory, tasksURL, taskURL, type UnifiedTask } from "./execution-history";
import { stateLabel, TaskControls, TaskStatus } from "./task-controls";
import { TaskDetail } from "./task-detail";

function TaskIndex({ project }: { project: string }) {
  const { eventTick, projects } = useConsoleContext();
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const router = useRouter();
  const [items, setItems] = useState<UnifiedTask[] | null>(null);
  const [ordinary, setOrdinary] = useState(new Map<number, Exploration>());
  const [research, setResearch] = useState(false);
  const [historyKey, setHistoryKey] = useState<string>();
  const [kind, setKind] = useState("");
  const [restricted, setRestricted] = useState(false);
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState("");
  const [sort, setSort] = useState<"created_at" | "updated_at">("created_at");
  const [desc, setDesc] = useState(true);
  const [creating, setCreating] = useState(false);
  const { files: attachments, change: setAttachments, error: invalid } = useTaskAttachments();
  const [deps, setDeps] = useState<Selected[]>([]);
  const [saving, setSaving] = useState(false);
  const [turboMode, setTurboMode] = useState(false);
  const [workerTradeTools, setWorkerTradeTools] = useState<string[] | null>(null);
  const [error, setError] = useState("");
  const [formError, setFormError] = useState("");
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
      if (serial.current === n) {
        setItems(result.tasks ?? []);
        setOrdinary(new Map(explorations.map((item) => [item.id, item])));
        setError("");
      }
    } catch (e) {
      if (serial.current === n) setError(String(e));
    }
  }, [project]);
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
  const visible = rows
    .filter(({ task, exp }) => {
      const run = task.latest_execution;
      const text = [
        task.key,
        task.title,
        "#" + task.key.split(":")[1],
        exp?.goal,
        exp?.description,
        task.kind === "research" ? "连续研究 continuous research" : "普通任务 react",
        run?.turbo_mode ? "turbo" : "",
        run?.restricted_writes ? "限制写入 restricted writes" : "",
      ]
        .join(" ")
        .toLowerCase();
      return (
        (!kind || task.kind === kind) &&
        (!filter || (run?.status || "waiting") === filter) &&
        text.includes(query.trim().toLowerCase())
      );
    })
    .sort((a, b) => (Date.parse(a[sort]) - Date.parse(b[sort])) * (desc ? -1 : 1));
  const href = (id: number) => `/tasks/?project=${project}&id=${id}`;
  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    const goal = String(data.get("goal")).trim();
    if (!goal || saving || invalid) return;
    setSaving(true);
    setFormError("");
    try {
      const minutes = Number(data.get("minutes"));
      const exp = await createTaskWithFiles(
        {
          project_id: Number(project),
          dependencies: choices(deps),
          goal,
          description: String(data.get("description")).trim(),
          max_workers: Number(data.get("workers")),
          deadline_unix: minutes ? Math.floor(Date.now() / 1000) + minutes * 60 : 0,
          auto_start: true,
          turbo_mode: turboMode,
          restricted_writes: restricted,
          acceptance: acceptanceFrom(data),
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
  if (research)
    return (
      <ResearchCreator
        project={project}
        onCancel={() => setResearch(false)}
        onCreated={(id) => router.push(`/research/?project=${project}&series=${id}`)}
      />
    );
  return (
    <div className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="flex items-center gap-2 text-xl font-semibold">
          <ListChecks className="size-5" />
          {t("任务管理", "Tasks")}
          <span className="text-sm font-normal text-muted-foreground">{items?.length}</span>
        </h1>
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="outline" onClick={() => setResearch(true)}>
            <Plus />
            {t("新建连续研究", "New research series")}
          </Button>
          <Button size="sm" variant="outline" onClick={() => void reload()}>
            <RefreshCw />
            {consoleCopy[locale].refresh}
          </Button>
          <Button
            size="sm"
            onClick={() => {
              setAttachments([]);
              setDeps([]);
              setTurboMode(false);
              setRestricted(false);
              setCreating(true);
              setFormError("");
            }}
          >
            <Plus />
            {t("新建普通任务", "New standard task")}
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
          aria-label={t("任务类型", "Task type")}
          className="h-9 rounded-md border bg-background px-3 text-sm"
          value={kind}
          onChange={(ev) => setKind(ev.target.value)}
        >
          <option value="">{t("全部类型", "All types")}</option>
          <option value="react">{t("普通任务", "Standard")}</option>
          <option value="research">{t("连续研究", "Continuous research")}</option>
        </select>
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
                const single = task.kind === "react";
                const rootId = task.key.split(":")[1];
                const latestExpId = latest?.exploration_id;
                const target =
                  single && latestExpId
                    ? `/tasks/?project=${project}&id=${latestExpId}&root=${rootId}`
                    : taskURL(project, task);
                const id = rootId;
                const schedule = task.triggers?.find((item) => item.enabled && item.next_at);
                return (
                  <tr key={task.key} className="border-t hover:bg-muted/30 [&>td]:px-2 [&>td]:py-3 xl:[&>td]:px-3">
                    <td className="hidden sm:table-cell">
                      <Link className="font-mono text-sm font-medium text-primary hover:underline" href={target}>
                        #{id}
                      </Link>
                    </td>
                    <td className="w-full max-w-0 min-w-32 xl:min-w-44">
                      <Link className="block hover:underline" href={target}>
                        <span className="mr-2 text-xs font-medium text-primary sm:hidden">#{id}</span>
                        <Badge variant={single ? "outline" : "secondary"} className="mr-1 mb-1">
                          {single ? t("普通任务", "Standard") : t("连续研究", "Continuous research")}
                        </Badge>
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
                        <div className="line-clamp-2 wrap-anywhere font-medium">
                          {single ? exp?.goal || task.title : task.title}
                        </div>
                        {single && exp?.description && (
                          <div className="mt-1 truncate text-xs text-muted-foreground">{exp.description}</div>
                        )}
                        {schedule?.next_at && (
                          <div className="mt-1 truncate text-xs text-muted-foreground">
                            {t("下次执行", "Next run")} · {new Date(schedule.next_at).toLocaleString(locale)}
                          </div>
                        )}
                      </Link>
                      <Button
                        variant="outline"
                        size="sm"
                        className="mt-1.5 h-8 border-primary/40 text-primary"
                        onClick={() => setHistoryKey(task.key)}
                      >
                        {single ? t("重复与历史", "Repeat & history") : t("执行历史", "History")} ·{" "}
                        {task.execution_count}
                      </Button>
                      {single && latestExpId && String(latestExpId) !== rootId && (
                        <span className="ml-2 text-xs text-muted-foreground">
                          {t(`最新 #${latestExpId}`, `Latest #${latestExpId}`)}
                        </span>
                      )}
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
                        {single && exp && (
                          <>
                            <TaskControls task={exp} reload={reload} compact />
                            <DeleteResource compact task={exp} onDeleted={() => void reload()} />
                          </>
                        )}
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
      {(() => {
        const activeHistory = historyKey ? items?.find((item) => item.key === historyKey) : undefined;
        return (
          activeHistory && (
            <ExecutionHistory
              task={activeHistory}
              project={project}
              onRefresh={() => void reload()}
              onClose={() => setHistoryKey(undefined)}
            />
          )
        );
      })()}
      <Sheet
        open={creating}
        onOpenChange={(v) => {
          if (!saving) setCreating(v);
        }}
      >
        <SheetContent className="w-full! sm:max-w-xl!">
          <SheetHeader className="border-b p-5">
            <SheetTitle>{t("新建普通任务", "New standard task")}</SheetTitle>
            <SheetDescription>{projects.find((p) => String(p.id) === project)?.name}</SheetDescription>
          </SheetHeader>
          <form className="flex min-h-0 flex-1 flex-col" onSubmit={create}>
            <div className="flex-1 space-y-5 overflow-y-auto px-5 py-2">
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
              {formError && (
                <p role="alert" className="text-destructive">
                  {formError}
                </p>
              )}
            </div>
            <div className="flex justify-end gap-2 border-t p-5">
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
