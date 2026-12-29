"use client";

import { Suspense, useCallback, useEffect, useMemo, useState } from "react";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";

import {
  ArrowRight,
  CalendarClock,
  ChevronRight,
  ExternalLink,
  GitCompare,
  History,
  Info,
  LayoutDashboard,
  LayoutGrid,
  SlidersHorizontal,
  Table as TableIcon,
  Trash2,
  Zap,
} from "lucide-react";

import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import {
  BackButton,
  LineNav,
  ListPager,
  ModuleBlock,
  ModuleCard,
  usePagedItems,
} from "@/components/console/detail-layout";
import { MarkdownFileView } from "@/components/console/markdown-file-view";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import {
  type AdvancementMode,
  advancementModeLabel,
  type ContinuityMode,
  continuityModeLabel,
  type Interval,
  type ResearchSeriesView,
  resolveResearchSeriesView,
  type SourceItem,
  type Week,
} from "@/lib/research-brief";
import {
  changeLabel,
  diffKindTone,
  filterResearchDiffItems,
  formatResearchValue,
  inferRecordTitle,
  isHttpUrl,
  issueLabel,
  paginateResearchDiffItems,
  type ResearchDiffItem,
  type ResearchDiffTone,
  type ResearchIssue,
  researchStatusLabel,
} from "@/lib/research-diff";
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

import { ResearchAutomation, ResearchScheduleStatus } from "./automation";
import { ResearchCreator } from "./create";
import { ResearchPeriodConfig } from "./period-config";

const RESEARCH_LIST_PAGE_SIZE = 10;

type Series = { id: number; title: string; baseline_version_id?: number; turbo_mode?: boolean; created_at?: string };
type SeriesSummary = { periods: Period[]; versions: Version[] };
type ResearchVersionData = {
  headline?: string;
  highlights?: string[];
  collected_at?: string;
  report_file?: string;
  records?: Record<string, unknown>[];
  next_period_notes?: string;
  checks?: { source_id: string; checked_at: string; status: string; receipt_id?: number; reason?: string }[];
  evidence?: { receipt_ids?: number[]; fact_ids?: number[] };
};
type Period = {
  id: number;
  period_no: number;
  task_status?: string;
  task_revision?: number;
  extra_requirements?: string;
  frozen_input?: {
    title?: string;
    scope?: {
      objective?: string;
      deliverable_spec?: string;
      methodology?: string;
      record_key?: string;
      continuity_mode?: ContinuityMode;
      advancement_mode?: AdvancementMode;
      turbo_mode?: boolean;
      sources?: SourceItem[];
    };
    extra_requirements?: string;
    weekly?: Week;
    interval?: Interval;
  };
  exploration_id?: number;
  source_version_id?: number;
  previous_baseline_version_id?: number;
  status: string;
  created_at?: string;
};
type Version = {
  id: number;
  period_id: number;
  revision: number;
  created_at: string;
  data?: ResearchVersionData;
  report?: string;
  status: string;
  exploration_id?: number;
  baseline_blockers?: ResearchIssue[];
};
type Diff = {
  from_headline?: string;
  to_headline?: string;
  from_collected_at?: string;
  to_collected_at?: string;
  record_key?: string;
  summary: Record<string, number>;
  items: ResearchDiffItem[];
  checks?: { source_id: string; checked_at: string; status: string; receipt_id?: number; reason?: string }[];
};

function ResearchView() {
  const { projectId } = useConsoleContext();
  const params = useSearchParams();
  const router = useRouter();
  const urlProject = params.get("project");
  const seriesId = !urlProject || urlProject === projectId ? Number(params.get("series") || 0) : 0;
  useEffect(() => {
    if (!projectId || !urlProject || urlProject === projectId) return;
    router.replace(`/research/?project=${encodeURIComponent(projectId)}`);
  }, [projectId, router, urlProject]);
  if (!projectId) return <EmptyDomain />;
  return <ResearchPageInner key={`${projectId}-${seriesId}`} projectId={projectId} seriesId={seriesId} />;
}

const TASK_STATUS_BADGE: Record<string, string> = {
  open: "border-sky-300/80 bg-sky-100/80 text-sky-800 dark:border-sky-400/35 dark:bg-sky-500/20 dark:text-sky-200",
  achieved:
    "border-emerald-300/80 bg-emerald-100/80 text-emerald-800 dark:border-emerald-400/35 dark:bg-emerald-500/20 dark:text-emerald-200",
  paused:
    "border-amber-300/80 bg-amber-100/80 text-amber-900 dark:border-amber-400/35 dark:bg-amber-500/20 dark:text-amber-200",
  failed:
    "border-rose-300/80 bg-rose-100/80 text-rose-800 dark:border-rose-400/35 dark:bg-rose-500/20 dark:text-rose-200",
  cancelled:
    "border-rose-300/80 bg-rose-100/80 text-rose-800 dark:border-rose-400/35 dark:bg-rose-500/20 dark:text-rose-200",
};

const VERSION_STATUS_BADGE: Record<string, string> = {
  confirmed:
    "border-emerald-300/80 bg-emerald-100/80 text-emerald-800 dark:border-emerald-400/35 dark:bg-emerald-500/20 dark:text-emerald-200",
  accepted: "border-sky-300/80 bg-sky-100/80 text-sky-800 dark:border-sky-400/35 dark:bg-sky-500/20 dark:text-sky-200",
  validated: "border-sky-300/80 bg-sky-100/80 text-sky-800 dark:border-sky-400/35 dark:bg-sky-500/20 dark:text-sky-200",
  draft:
    "border-amber-300/80 bg-amber-100/80 text-amber-900 dark:border-amber-400/35 dark:bg-amber-500/20 dark:text-amber-200",
  rejected:
    "border-rose-300/80 bg-rose-100/80 text-rose-800 dark:border-rose-400/35 dark:bg-rose-500/20 dark:text-rose-200",
  failed:
    "border-rose-300/80 bg-rose-100/80 text-rose-800 dark:border-rose-400/35 dark:bg-rose-500/20 dark:text-rose-200",
};

const DIFF_TONE_BADGE: Record<ResearchDiffTone, string> = {
  positive:
    "border-emerald-300/80 bg-emerald-100/80 text-emerald-800 dark:border-emerald-400/35 dark:bg-emerald-500/20 dark:text-emerald-200",
  negative:
    "border-rose-300/80 bg-rose-100/80 text-rose-800 dark:border-rose-400/35 dark:bg-rose-500/20 dark:text-rose-200",
  changed:
    "border-amber-300/80 bg-amber-100/80 text-amber-900 dark:border-amber-400/35 dark:bg-amber-500/20 dark:text-amber-200",
  warning:
    "border-orange-300/80 bg-orange-100/80 text-orange-800 dark:border-orange-400/35 dark:bg-orange-500/20 dark:text-orange-200",
  neutral: "border-border/70 bg-muted/60 text-muted-foreground dark:bg-muted/30",
};

function taskStatusLabel(state: string, zh: boolean) {
  const labels: Record<string, [string, string]> = {
    open: ["执行中", "Running"],
    paused: ["已暂停", "Paused"],
    cancelled: ["已取消", "Cancelled"],
    failed: ["失败", "Failed"],
    achieved: ["已达成", "Completed"],
  };
  return labels[state]?.[zh ? 0 : 1] ?? state;
}

function ResearchPageInner({ projectId, seriesId }: { projectId: string; seriesId: number }) {
  const params = useSearchParams();
  const router = useRouter();
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const [series, setSeries] = useState<Series[]>([]);
  const [summaries, setSummaries] = useState<Record<number, SeriesSummary>>({});
  const [current, setCurrent] = useState<Series>();
  const [periods, setPeriods] = useState<Period[]>([]);
  const [versions, setVersions] = useState<Version[]>([]);
  const [from, setFrom] = useState(params.get("from") ?? "");
  const [to, setTo] = useState(params.get("to") ?? "");
  const [diff, setDiff] = useState<Diff>();
  const [detailItem, setDetailItem] = useState<ResearchDiffItem | null>(null);
  const [filter, setFilter] = useState("");
  const [kind, setKind] = useState("");
  const [page, setPage] = useState(0);
  const [listPage, setListPage] = useState(0);
  const [listTotal, setListTotal] = useState(0);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const paramFrom = params.get("from");
  const paramTo = params.get("to");
  const mode: "list" | ResearchSeriesView =
    seriesId <= 0 ? "list" : resolveResearchSeriesView(params.get("view"), paramTo !== null || paramFrom !== null);
  const [creating, setCreating] = useState(false);

  useEffect(() => {
    if (paramTo !== null) {
      setTo(paramTo);
      setError("");
    }
    if (paramFrom !== null) {
      setFrom(paramFrom);
    } else if (paramTo !== null) {
      setFrom((prev) => (prev === paramTo ? "" : prev));
    }
  }, [paramFrom, paramTo]);

  const load = useCallback(async () => {
    if (seriesId <= 0) {
      const list = await runtimeFetch<{ items: Series[]; total?: number }>(
        `/api/v1/projects/${projectId}/research?page=${listPage}&page_size=${RESEARCH_LIST_PAGE_SIZE}`,
      );
      const total = list.total ?? list.items.length;
      const pages = Math.max(1, Math.ceil(total / RESEARCH_LIST_PAGE_SIZE) || 1);
      if (listPage > 0 && listPage >= pages) {
        setListPage(pages - 1);
        return;
      }
      setListTotal(total);
      setSeries(list.items);
      setCurrent(undefined);
      setPeriods([]);
      setVersions([]);
      setLoaded(true);
      const settled = await Promise.allSettled(
        list.items.map((item) =>
          runtimeFetch<{ series: Series; periods: Period[]; versions: Version[] }>(
            `/api/v1/projects/${projectId}/research/${item.id}`,
          ),
        ),
      );
      const next: Record<number, SeriesSummary> = {};
      for (const res of settled) {
        if (res.status === "fulfilled") {
          next[res.value.series.id] = { periods: res.value.periods ?? [], versions: res.value.versions ?? [] };
        }
      }
      setSummaries(next);
      return;
    }
    const detail = await runtimeFetch<{ series: Series; periods: Period[]; versions: Version[] }>(
      `/api/v1/projects/${projectId}/research/${seriesId}`,
    );
    setSeries([detail.series]);
    setCurrent(detail.series);
    setPeriods(detail.periods ?? []);
    const results = detail.versions ?? [];
    setVersions(results);
    const baseline = detail.series.baseline_version_id;
    const latest = results.at(-1);
    const prior = baseline === latest?.id ? results.at(-2)?.id : (baseline ?? results.at(-2)?.id);
    setTo((prev) => (results.some((v) => String(v.id) === prev) ? prev : String(latest?.id ?? "")));
    setFrom((prev) => (results.some((v) => String(v.id) === prev) ? prev : String(prior ?? "")));
    setLoaded(true);
  }, [projectId, seriesId, listPage]);

  useEffect(() => {
    void load().catch((e: unknown) => setError(e instanceof Error ? e.message : "error"));
  }, [load]);

  useEffect(() => {
    setDiff(undefined);
    setDetailItem(null);
    setFilter("");
    setKind("");
    setPage(0);
    if (!loaded || !from || !to || from === to) return;
    const controller = new AbortController();
    void runtimeFetch<Diff>(`/api/v1/projects/${projectId}/research/diff?from=${from}&to=${to}`, {
      signal: controller.signal,
    })
      .then(setDiff)
      .catch((e: unknown) => {
        if (!controller.signal.aborted) setError(e instanceof Error ? e.message : "error");
      });
    return () => controller.abort();
  }, [from, to, projectId, loaded]);

  useEffect(() => {
    if (!current || creating || busy) return;
    const timer = setInterval(() => {
      if (!document.hidden)
        void load().catch(() => setError(zh ? "读取研究失败，请刷新" : "Refresh to reload research."));
    }, 30000);
    return () => clearInterval(timer);
  }, [current, creating, busy, load, zh]);

  const items = useMemo(() => filterResearchDiffItems(diff?.items ?? [], filter, kind), [diff, filter, kind]);
  const paged = useMemo(() => paginateResearchDiffItems(items, page), [items, page]);
  const requestedPeriod = Number(params.get("period"));
  const overviewPeriods = useMemo(() => periods.slice().reverse(), [periods]);
  const historyPeriods = useMemo(
    () =>
      overviewPeriods.filter((period) => mode !== "history" || !requestedPeriod || period.id === requestedPeriod),
    [overviewPeriods, mode, requestedPeriod],
  );
  const pagedHistory = usePagedItems(historyPeriods, `${seriesId}-${historyPeriods.length}`);
  const listPages = Math.max(1, Math.ceil(listTotal / RESEARCH_LIST_PAGE_SIZE) || 1);
  const base = `/research/?project=${projectId}&series=${current?.id}`;

  function navigateView(next: ResearchSeriesView) {
    if (next === "overview") router.push(base);
    else router.push(`${base}&view=${next}`);
  }

  const navItems = [
    { id: "overview", label: t("研究概况", "Overview"), icon: LayoutDashboard },
    { id: "results", label: t("成果报告与记录", "Report & records"), icon: GitCompare },
    { id: "config", label: t("研究配置与来源", "Scope & sources"), icon: SlidersHorizontal },
    { id: "schedule", label: t("周期研究计划", "Recurring schedule"), icon: CalendarClock },
    { id: "history", label: t("研究历史", "Research history"), icon: History },
  ];

  const first = periods[0];
  const latestPeriod = periods.at(-1);
  const latestVersion = versions.at(-1);
  const firstResult = versions.findLast((v) => v.period_id === first?.id && v.revision === first.task_revision);
  const selectedVersion = versions.find((v) => String(v.id) === to);
  const selectedPeriod = periods.find((p) => p.id === selectedVersion?.period_id);
  const activeScope = latestPeriod?.frozen_input?.scope ?? first?.frozen_input?.scope;
  const confirmedCount = versions.filter((v) => v.status === "confirmed").length;
  const readyForReview =
    selectedPeriod?.task_status === "achieved" && selectedPeriod.task_revision === selectedVersion?.revision;

  function label(v: Version) {
    const no = periods.find((p) => p.id === v.period_id)?.period_no;
    const state =
      v.id === current?.baseline_version_id
        ? t("当前基准", "Baseline")
        : v.status === "confirmed"
          ? t("已确认", "Confirmed")
          : researchStatusLabel(v.status, zh);
    return (
      t(`第 ${no} 期`, `Period ${no}`) +
      " · V" +
      v.id +
      " · " +
      state +
      " · " +
      new Date(v.created_at).toLocaleDateString()
    );
  }

  const selector = "h-10 w-full min-w-0 rounded-lg border bg-background px-2 text-sm";
  const options = versions
    .slice()
    .reverse()
    .map((v) => (
      <option key={v.id} value={v.id}>
        {label(v)}
      </option>
    ));
  const canReject = selectedVersion && ["validated", "accepted"].includes(selectedVersion.status);

  async function accept() {
    if (!to) return;
    setBusy(true);
    setError("");
    try {
      await runtimeMutate(`/api/v1/projects/${projectId}/research/versions/${to}/accept`, {});
      await load();
    } catch {
      setError(
        t(
          "请先确认任务已完成、证据有效且选中的是本期结算版本。",
          "Check task completion, evidence and the selected final version.",
        ),
      );
    } finally {
      setBusy(false);
    }
  }

  async function confirm() {
    if (!current?.id || !to) return;
    setBusy(true);
    setError("");
    try {
      await runtimeMutate(`/api/v1/projects/${projectId}/research/${current.id}/baseline`, {
        version_id: Number(to),
        expected_baseline_version_id: current.baseline_version_id ?? null,
      });
      await load();
    } catch {
      setError(t("基准或来源可能已变更，请刷新后核对最新成果。", "Check the latest baseline and refresh."));
    } finally {
      setBusy(false);
    }
  }

  async function reject(rework: boolean) {
    if (!current?.id || !to) return;
    setBusy(true);
    try {
      await runtimeMutate(`/api/v1/projects/${projectId}/research/${current.id}/reject`, {
        version_id: Number(to),
        rework,
        reason: rework ? "rework" : "reject",
      });
      await load();
    } catch (err) {
      setError(err instanceof RuntimeAPIError ? err.message : t("操作失败", "Action failed"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="space-y-4">
      {mode === "list" && (
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h1 className="font-semibold text-xl">{t("连续研究", "Continuous research")}</h1>
          {listTotal > 0 && (
            <Button variant="outline" onClick={() => setCreating(!creating)}>
              {creating ? t("收起创建表单", "Hide form") : t("新建连续研究", "New research series")}
            </Button>
          )}
        </div>
      )}
      {error && (
        <p className="text-destructive" role="alert">
          {error}
        </p>
      )}
      {!loaded && !error && <p role="status">{t("读取研究中…", "Loading research…")}</p>}

      {loaded && mode === "list" && (
        <>
          {(listTotal === 0 || creating) && (
            <ResearchCreator
              project={projectId}
              onCreated={(id) => {
                setCreating(false);
                router.push(`/research/?project=${projectId}&series=${id}`);
              }}
              onCancel={() => setCreating(false)}
            />
          )}
          {listTotal > 0 && (
            <ModuleCard tone="violet" title={t("研究任务", "Research series")}>
              <ul className="space-y-2">
                {series.map((item) => {
                  const summary = summaries[item.id];
                  const last = summary?.periods.at(-1);
                  const latestVer = summary?.versions.at(-1);
                  const meta: string[] = [];
                  if (summary) {
                    meta.push(t(`共 ${summary.periods.length} 期`, `${summary.periods.length} periods`));
                    if (last) {
                      meta.push(t(`最新第 ${last.period_no} 期`, `Latest period ${last.period_no}`));
                      if (last.task_status) meta.push(taskStatusLabel(last.task_status, zh));
                    }
                  }
                  if (latestVer) {
                    meta.push(`V${latestVer.id} ${researchStatusLabel(latestVer.status, zh)}`);
                  }
                  if (item.created_at) {
                    meta.push(
                      t(
                        `创建于 ${new Date(item.created_at).toLocaleDateString()}`,
                        `Created ${new Date(item.created_at).toLocaleDateString()}`,
                      ),
                    );
                  }
                  return (
                    <li key={item.id}>
                      <Link
                        href={`/research/?project=${projectId}&series=${item.id}`}
                        className="flex items-center justify-between gap-3 rounded-lg border p-3 transition-colors hover:bg-muted"
                      >
                        <div className="min-w-0 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <p className="wrap-anywhere font-medium text-sm">{item.title}</p>
                            {item.turbo_mode && (
                              <Badge
                                variant="secondary"
                                className="gap-1 bg-amber-100 text-amber-900 dark:bg-amber-950 dark:text-amber-200"
                              >
                                <Zap className="size-3" />
                                Turbo
                              </Badge>
                            )}
                          </div>
                          {latestVer?.data?.headline && (
                            <p className="line-clamp-2 text-foreground/80 text-xs">{latestVer.data.headline}</p>
                          )}
                          <p className="text-muted-foreground text-xs">{meta.join(" · ")}</p>
                        </div>
                        <ChevronRight className="size-4 shrink-0 text-muted-foreground" />
                      </Link>
                    </li>
                  );
                })}
              </ul>
              <ListPager page={listPage} pages={listPages} total={listTotal} onPage={setListPage} />
            </ModuleCard>
          )}
        </>
      )}

      {loaded && current && mode !== "list" && (
        <>
          <div className="space-y-2">
            <BackButton href={`/tasks/?project=${projectId}`}>{t("返回任务列表", "Back to tasks")}</BackButton>
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div className="flex flex-wrap items-center gap-2">
                <h1 className="font-semibold text-xl">{current.title}</h1>
                {(current.turbo_mode ?? activeScope?.turbo_mode) && (
                  <Badge
                    variant="secondary"
                    className="gap-1 bg-amber-100 text-amber-900 dark:bg-amber-950 dark:text-amber-200"
                  >
                    <Zap className="size-3" />
                    Turbo
                  </Badge>
                )}
              </div>
              <DeleteResearchSeries
                project={projectId}
                series={current}
                periods={periods}
                onDeleted={() => router.push(`/tasks/?project=${projectId}`)}
              />
            </div>
          </div>
          <LineNav
            label={t("连续研究二级菜单", "Research sections")}
            items={navItems}
            value={mode}
            onChange={(id) => navigateView(id as ResearchSeriesView)}
          />
        </>
      )}

      {loaded && current && mode === "overview" && (
        <>
          <ModuleCard tone="sky" title={t("研究概况", "Research overview")}>
            <div className="grid gap-3 text-sm sm:grid-cols-2 lg:grid-cols-4">
              <ModuleBlock title={t("已执行期数", "Periods run")}>
                <p className="font-medium">{periods.length}</p>
              </ModuleBlock>
              <ModuleBlock title={t("最新一期", "Latest period")}>
                {latestPeriod ? (
                  <p className="font-medium">
                    {t(`第 ${latestPeriod.period_no} 期`, `Period ${latestPeriod.period_no}`)}
                    {latestPeriod.task_status ? ` · ${taskStatusLabel(latestPeriod.task_status, zh)}` : ""}
                    {latestPeriod.exploration_id ? (
                      <>
                        {" · "}
                        <Link
                          className="underline"
                          href={`/tasks/?project=${projectId}&id=${latestPeriod.exploration_id}`}
                        >
                          {t("任务", "Task")} #{latestPeriod.exploration_id}
                        </Link>
                      </>
                    ) : null}
                  </p>
                ) : (
                  <p className="text-muted-foreground">{t("暂无期次", "No periods yet")}</p>
                )}
              </ModuleBlock>
              <ModuleBlock title={t("延续与推进", "Modes")}>
                <p className="font-medium text-xs">
                  {continuityModeLabel(activeScope?.continuity_mode, zh)} ·{" "}
                  {advancementModeLabel(activeScope?.advancement_mode, zh)}
                </p>
              </ModuleBlock>
              <ModuleBlock title={t("成果版本", "Result versions")}>
                <p className="font-medium">
                  {versions.length}
                  {confirmedCount > 0 ? t(`（已确认 ${confirmedCount}）`, ` (${confirmedCount} confirmed)`) : ""}
                </p>
              </ModuleBlock>
            </div>
          </ModuleCard>

          {latestVersion && latestVersion.status !== "draft" && (
            <ModuleCard
              tone="emerald"
              title={t(`最新成果 · V${latestVersion.id}`, `Latest result · V${latestVersion.id}`)}
              actions={
                <Button asChild size="sm">
                  <Link href={`${base}&view=results&to=${latestVersion.id}`}>
                    {t("阅读完整报告与记录", "Read full report & records")}
                  </Link>
                </Button>
              }
            >
              <div className="space-y-2 text-sm">
                <p className="font-semibold leading-snug">
                  {latestVersion.data?.headline || t("已完成本期研究", "Period complete")}
                </p>
                {!!latestVersion.data?.highlights?.length && (
                  <ul className="list-disc space-y-1 pl-5 text-muted-foreground text-xs">
                    {latestVersion.data.highlights.slice(0, 5).map((h, i) => (
                      <li key={i}>{h}</li>
                    ))}
                  </ul>
                )}
                {!!latestVersion.data?.records?.length && (
                  <p className="text-muted-foreground text-xs">
                    {t(
                      `包含 ${latestVersion.data.records.length} 条结构化记录`,
                      `Includes ${latestVersion.data.records.length} structured records`,
                    )}
                  </p>
                )}
              </div>
            </ModuleCard>
          )}

          {!current.baseline_version_id && first && (
            <FirstPeriodStatus
              project={projectId}
              first={first}
              result={firstResult}
              advancementMode={activeScope?.advancement_mode}
              configHref={`${base}&view=config`}
              review={() => {
                if (firstResult) router.push(`${base}&view=results&to=${firstResult.id}`);
              }}
            />
          )}

          <ModuleCard
            tone="indigo"
            title={t("每一期情况", "Period status")}
            actions={
              <Link href={`${base}&view=history`} className="font-medium text-xs underline">
                {t("查看研究历史", "View history")}
              </Link>
            }
          >
            {periods.length === 0 ? (
              <p className="text-muted-foreground text-xs">{t("暂无期次", "No periods yet")}</p>
            ) : (
              <>
                <ul className="space-y-2 text-sm">
                  {overviewPeriods.slice(0, 20).map((period) => {
                    const periodVersions = versions.filter((item) => item.period_id === period.id);
                    const latestVer = periodVersions.at(-1);
                    const isBaseline = Boolean(latestVer && latestVer.id === current.baseline_version_id);
                    const blockerCount = latestVer?.baseline_blockers?.length ?? 0;
                    const resultHref = latestVer
                      ? `${base}&view=results&to=${latestVer.id}` +
                        (period.previous_baseline_version_id ? `&from=${period.previous_baseline_version_id}` : "")
                      : "";
                    return (
                      <li
                        key={period.id}
                        className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-background/70 bg-background/75 p-3 dark:border-white/10 dark:bg-background/40"
                      >
                        <div className="min-w-0 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="font-semibold">
                              {t(`第 ${period.period_no} 期`, `Period ${period.period_no}`)}
                            </span>
                            {period.task_status && (
                              <Badge
                                variant="outline"
                                className={TASK_STATUS_BADGE[period.task_status] ?? DIFF_TONE_BADGE.neutral}
                              >
                                {taskStatusLabel(period.task_status, zh)}
                              </Badge>
                            )}
                            {period.exploration_id && (
                              <Link
                                className="text-xs underline"
                                href={`/tasks/?project=${projectId}&id=${period.exploration_id}`}
                              >
                                {t("任务", "Task")} #{period.exploration_id}
                              </Link>
                            )}
                            {period.created_at && (
                              <span className="text-muted-foreground text-xs tabular-nums">
                                {new Date(period.created_at).toLocaleString(zh ? "zh-CN" : "en-GB")}
                              </span>
                            )}
                          </div>
                          {latestVer?.data?.headline && (
                            <p className="line-clamp-1 text-muted-foreground text-xs">{latestVer.data.headline}</p>
                          )}
                        </div>
                        <div className="flex flex-wrap items-center gap-2 text-xs">
                          {latestVer ? (
                            <>
                              <span className="font-mono text-muted-foreground">V{latestVer.id}</span>
                              <Badge
                                variant="outline"
                                className={
                                  isBaseline
                                    ? VERSION_STATUS_BADGE.confirmed
                                    : (VERSION_STATUS_BADGE[latestVer.status] ?? DIFF_TONE_BADGE.neutral)
                                }
                              >
                                {isBaseline ? t("当前基准", "Baseline") : researchStatusLabel(latestVer.status, zh)}
                              </Badge>
                              {blockerCount > 0 && (
                                <Link
                                  href={`${base}&view=config`}
                                  className="font-medium text-amber-700 underline dark:text-amber-300"
                                >
                                  {t(`${blockerCount} 项阻塞`, `${blockerCount} blockers`)}
                                </Link>
                              )}
                              <Link className="font-medium underline" href={resultHref}>
                                {t("查看成果", "View result")}
                              </Link>
                            </>
                          ) : (
                            <span className="text-muted-foreground">{t("尚未提交成果", "No result yet")}</span>
                          )}
                        </div>
                      </li>
                    );
                  })}
                </ul>
                <ListPager
                  page={pagedHistory.page}
                  pages={pagedHistory.pages}
                  total={pagedHistory.total}
                  onPage={pagedHistory.setPage}
                />
              </>
            )}
          </ModuleCard>

          <ResearchScheduleStatus
            project={projectId}
            series={current.id}
            baseline={current.baseline_version_id}
            suggested={periods[0]?.frozen_input?.interval ?? periods[0]?.frozen_input?.weekly}
            scheduleHref={`${base}&view=schedule`}
          />
        </>
      )}

      {loaded && current && mode === "config" && (
        <ResearchPeriodConfig
          key={`cfg-${current.id}-${periods.at(-1)?.id ?? 0}-${latestVersionRevisionKey(versions)}`}
          project={projectId}
          seriesId={current.id}
          seriesTitle={current.title}
          seriesTurboMode={Boolean(current.turbo_mode ?? activeScope?.turbo_mode)}
          periods={periods}
          versions={versions}
          onUpdated={load}
        />
      )}

      {loaded && current && mode === "schedule" && (
        <ResearchAutomation
          key={`${projectId}-${current.id}-${current.baseline_version_id ?? 0}`}
          project={projectId}
          series={current.id}
          baseline={current.baseline_version_id}
          suggested={periods[0]?.frozen_input?.interval ?? periods[0]?.frozen_input?.weekly}
          confirmed={versions
            .filter((v) => v.status === "confirmed" || v.status === "validated" || v.status === "accepted")
            .map((v) => ({ id: v.id, label: label(v) }))}
          onChanged={() => void load()}
        />
      )}

      {loaded &&
        current &&
        mode === "history" &&
        (periods.length === 0 ? (
          <p className="text-muted-foreground text-sm">{t("暂无期次", "No periods yet")}</p>
        ) : (
          <ModuleCard tone="indigo" title={`${t("期次记录", "Period records")} · ${periods.length}`}>
            {requestedPeriod > 0 && (
              <Link className="text-sm underline" href={`${base}&view=history`}>
                {t("查看全部期次", "Show all periods")}
              </Link>
            )}
            <ol className="space-y-2 text-sm">
              {pagedHistory.items.map((period) => {
                const periodVersions = versions.filter((item) => item.period_id === period.id);
                return (
                  <li
                    key={period.id}
                    className="rounded-lg border border-background/70 bg-background/75 p-3 dark:border-white/10 dark:bg-background/40"
                  >
                    <ModuleBlock title={`${t("第", "Period")} ${period.period_no}`}>
                      {period.exploration_id && (
                        <p>
                          <Link className="underline" href={`/tasks/?project=${projectId}&id=${period.exploration_id}`}>
                            {t("任务", "Task")} #{period.exploration_id}
                          </Link>
                          {period.source_version_id
                            ? ` · ${t("参考上期", "Previous")} V${period.source_version_id}`
                            : ""}
                        </p>
                      )}
                      {periodVersions.map((version) => {
                        const resultHref =
                          `${base}&view=results&to=${version.id}` +
                          (period.previous_baseline_version_id ? `&from=${period.previous_baseline_version_id}` : "");
                        return (
                          <div key={version.id} className="space-y-0.5 text-xs">
                            <p>
                              <Link className="font-medium underline" href={resultHref}>
                                V{version.id}
                              </Link>{" "}
                              · {researchStatusLabel(version.status, zh)}
                              {version.data?.headline ? ` · ${version.data.headline}` : ""}
                            </p>
                            {!!version.baseline_blockers?.length && (
                              <p className="text-amber-700 dark:text-amber-300">
                                {t("阻塞", "Blocked")}:{" "}
                                {version.baseline_blockers
                                  .slice(0, 5)
                                  .map((item) => issueLabel(item, zh))
                                  .join(" · ")}
                              </p>
                            )}
                          </div>
                        );
                      })}
                    </ModuleBlock>
                  </li>
                );
              })}
            </ol>
            <ListPager
              page={pagedHistory.page}
              pages={pagedHistory.pages}
              total={pagedHistory.total}
              onPage={pagedHistory.setPage}
            />
          </ModuleCard>
        ))}

      {loaded && current && mode === "results" && (
        <>
          {versions.length === 0 ? (
            <p className="text-muted-foreground text-sm">{t("暂无成果", "No results yet")}</p>
          ) : (
            <ModuleCard
              id="research-results"
              tone="teal"
              title={t("成果报告与结构化记录", "Report & structured records")}
            >
              <div className="grid gap-3 sm:grid-cols-2">
                <label className="min-w-0 space-y-1">
                  <span>{t("查看研究结果", "Result to review")}</span>
                  <select
                    className={selector}
                    disabled={busy}
                    value={to}
                    onChange={(e) => {
                      setTo(e.target.value);
                      setError("");
                    }}
                  >
                    {options}
                  </select>
                </label>
                {versions.length > 1 && (
                  <label className="min-w-0 space-y-1">
                    <span>{t("与哪个版本对比？", "Compare against")}</span>
                    <select className={selector} disabled={busy} value={from} onChange={(e) => setFrom(e.target.value)}>
                      <option value="">{t("只看本期", "No comparison")}</option>
                      {options}
                    </select>
                  </label>
                )}
              </div>

              {selectedVersion && (
                <div className="space-y-3 rounded-xl border bg-background/85 p-4 dark:bg-background/40">
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="min-w-0 space-y-1">
                      <h3 className="font-semibold text-base leading-snug">
                        {selectedVersion.data?.headline || t("本期研究结果", "Period result")}
                      </h3>
                      {selectedVersion.data?.collected_at && (
                        <p className="text-muted-foreground text-xs tabular-nums">
                          {t("采集时间", "Collected at")}: {selectedVersion.data.collected_at}
                        </p>
                      )}
                    </div>
                    <Badge
                      variant="outline"
                      className={VERSION_STATUS_BADGE[selectedVersion.status] ?? DIFF_TONE_BADGE.neutral}
                    >
                      {researchStatusLabel(selectedVersion.status, zh)}
                    </Badge>
                  </div>
                  {!!selectedVersion.data?.highlights?.length && (
                    <ul className="list-disc space-y-1 pl-5 text-sm">
                      {selectedVersion.data.highlights.map((h, i) => (
                        <li key={i} className="wrap-anywhere">
                          {h}
                        </li>
                      ))}
                    </ul>
                  )}
                  <div className="flex flex-wrap items-center gap-3 text-xs">
                    {to && (
                      <>
                        <a className="underline" href={`/api/v1/projects/${projectId}/research/versions/${to}/report`}>
                          {t("下载 Markdown 报告", "Download Markdown")}
                        </a>
                        <a className="underline" href={`/api/v1/projects/${projectId}/research/versions/${to}/data`}>
                          {t("下载 JSON 数据", "Download JSON")}
                        </a>
                      </>
                    )}
                    {selectedVersion.status === "validated" && (
                      <Button size="sm" disabled={busy || !readyForReview} onClick={() => void accept()}>
                        {t("验收本期成果", "Accept")}
                      </Button>
                    )}
                    {selectedVersion.status === "accepted" && (
                      <Button size="sm" disabled={busy || !readyForReview} onClick={() => void confirm()}>
                        {t("设为当前基准", "Set as baseline")}
                      </Button>
                    )}
                    {canReject && (
                      <>
                        <Button size="sm" variant="outline" disabled={busy} onClick={() => void reject(true)}>
                          {t("要求返工", "Request rework")}
                        </Button>
                        <Button size="sm" variant="ghost" disabled={busy} onClick={() => void reject(false)}>
                          {t("拒绝", "Reject")}
                        </Button>
                      </>
                    )}
                  </div>
                </div>
              )}

              {!!selectedVersion?.data?.records?.length && (
                <GenericRecordsViewer
                  records={selectedVersion.data.records}
                  recordKey={selectedPeriod?.frozen_input?.scope?.record_key}
                  zh={zh}
                />
              )}

              {selectedVersion?.report && (
                <ModuleBlock title={t("完整研究报告", "Full Markdown report")}>
                  <div className="rounded-lg border bg-background/90 p-3 dark:bg-background/50">
                    <MarkdownFileView
                      path={selectedVersion.data?.report_file || t("本期报告.md", "report.md")}
                      text={selectedVersion.report}
                      partial={false}
                    >
                      <pre className="max-h-[40rem] overflow-auto whitespace-pre-wrap break-words rounded bg-muted p-3 text-sm">
                        {selectedVersion.report}
                      </pre>
                    </MarkdownFileView>
                  </div>
                </ModuleBlock>
              )}

              {selectedVersion?.data?.next_period_notes && (
                <ModuleBlock title={t("留给下期的关注项", "Notes for next period")}>
                  <p className="whitespace-pre-wrap break-words text-sm">{selectedVersion.data.next_period_notes}</p>
                </ModuleBlock>
              )}

              {!!selectedVersion?.data?.checks?.length && (
                <details className="group rounded-lg border border-border/60 bg-background/60 px-3 py-2 text-xs dark:bg-background/30">
                  <summary className="flex cursor-pointer list-none items-center gap-1.5 text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
                    <ChevronRight className="size-3.5 shrink-0 transition-transform group-open:rotate-90" />
                    <span>
                      {t(
                        `来源核查记录（${selectedVersion.data.checks.length} 条）`,
                        `Source checks (${selectedVersion.data.checks.length})`,
                      )}
                    </span>
                  </summary>
                  <ul className="mt-2.5 list-disc space-y-1 border-border/60 border-t pt-2 pl-5 text-muted-foreground">
                    {selectedVersion.data.checks.map((check) => (
                      <li key={`${check.source_id}-${check.checked_at}`} className="wrap-anywhere">
                        {check.source_id} · {check.checked_at} · {check.status}
                        {check.receipt_id ? ` · ${t("回执", "Receipt")} #${check.receipt_id}` : ""}
                        {check.reason ? ` · ${check.reason}` : ""}
                      </li>
                    ))}
                  </ul>
                </details>
              )}
            </ModuleCard>
          )}

          {from && from !== to && diff && (
            <ModuleCard tone="amber" title={t("跨期变化对比", "Version comparison")}>
              {(diff.from_headline || diff.to_headline) && (
                <div className="flex flex-wrap items-center gap-2 rounded-lg border bg-background/70 p-3 text-xs dark:bg-background/35">
                  <span className="wrap-anywhere text-muted-foreground">{diff.from_headline || `V${from}`}</span>
                  <ArrowRight className="size-3.5 shrink-0 text-muted-foreground" />
                  <span className="wrap-anywhere font-medium text-foreground">{diff.to_headline || `V${to}`}</span>
                </div>
              )}
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-300/80 bg-emerald-100/80 px-2.5 py-1 font-semibold text-emerald-800 dark:border-emerald-400/35 dark:bg-emerald-500/20 dark:text-emerald-200">
                  <span>{t("新增", "Added")}</span>
                  <span className="tabular-nums">{diff.summary.added ?? 0}</span>
                </span>
                <span className="inline-flex items-center gap-1.5 rounded-full border border-amber-300/80 bg-amber-100/80 px-2.5 py-1 font-semibold text-amber-900 dark:border-amber-400/35 dark:bg-amber-500/20 dark:text-amber-200">
                  <span>{t("有变化", "Changed")}</span>
                  <span className="tabular-nums">{diff.summary.changed ?? 0}</span>
                </span>
                <span className="inline-flex items-center gap-1.5 rounded-full border border-rose-300/80 bg-rose-100/80 px-2.5 py-1 font-semibold text-rose-800 dark:border-rose-400/35 dark:bg-rose-500/20 dark:text-rose-200">
                  <span>{t("移除", "Removed")}</span>
                  <span className="tabular-nums">{diff.summary.removed ?? 0}</span>
                </span>
                <span className="inline-flex items-center gap-1.5 rounded-full border border-border/60 bg-background/60 px-2.5 py-1 text-muted-foreground dark:bg-background/30">
                  <span>{t("无变化", "Unchanged")}</span>
                  <span className="font-medium tabular-nums">{diff.summary.unchanged ?? 0}</span>
                </span>
              </div>
              {diff.items.length > 0 ? (
                <>
                  <div className="flex flex-col gap-2 sm:flex-row">
                    <Input
                      className="min-w-0 flex-1"
                      value={filter}
                      onChange={(e) => {
                        setFilter(e.target.value);
                        setPage(0);
                      }}
                      placeholder={t("按记录键、标题或字段筛选", "Filter by key, title or field")}
                    />
                    <select
                      aria-label={t("变化类型", "Change kind")}
                      className={`${selector} sm:w-44 sm:shrink-0`}
                      value={kind}
                      onChange={(e) => {
                        setKind(e.target.value);
                        setPage(0);
                      }}
                    >
                      <option value="">{t("全部类型", "All kinds")}</option>
                      {Array.from(new Set(diff.items.map((v) => v.kind))).map((k) => (
                        <option key={k} value={k}>
                          {changeLabel(k, zh)}
                        </option>
                      ))}
                    </select>
                  </div>
                  <div className="space-y-2.5">
                    {paged.items.map((item) => (
                      <ResearchDiffCard
                        key={`${item.kind}-${item.key}`}
                        item={item}
                        zh={zh}
                        onOpenDetail={() => setDetailItem(item)}
                      />
                    ))}
                  </div>
                  <ListPager page={paged.page} pages={paged.pages} total={paged.total} onPage={setPage} />
                </>
              ) : (
                <p className="text-muted-foreground text-xs">
                  {t(
                    "两期未提供可按键对比的 records 数组，请直接对照上方报告结论。",
                    "No keyed records array to diff. Compare the reports above directly.",
                  )}
                </p>
              )}
              <ResearchDiffDetailDialog
                item={detailItem}
                open={Boolean(detailItem)}
                onOpenChange={(open) => {
                  if (!open) setDetailItem(null);
                }}
                zh={zh}
              />
            </ModuleCard>
          )}
        </>
      )}
    </div>
  );
}

export default function ResearchPage() {
  return (
    <Suspense>
      <ResearchView />
    </Suspense>
  );
}

function GenericValue({ value, zh }: { value: unknown; zh: boolean }) {
  if (value == null || value === "") return <span className="text-muted-foreground">—</span>;
  if (isHttpUrl(value)) {
    return (
      <a
        href={value}
        target="_blank"
        rel="noopener noreferrer"
        className="inline-flex items-center gap-1 break-all font-medium text-primary underline underline-offset-2 hover:opacity-80"
      >
        <span>{value}</span>
        <ExternalLink className="size-3 shrink-0" />
      </a>
    );
  }
  if (typeof value === "boolean") return <span>{value ? (zh ? "是" : "Yes") : zh ? "否" : "No"}</span>;
  if (typeof value === "number" || typeof value === "string") {
    return <span className="wrap-anywhere whitespace-pre-wrap">{String(value)}</span>;
  }
  if (Array.isArray(value)) {
    if (value.length === 0) return <span className="text-muted-foreground">[]</span>;
    const allObjects = value.every((item) => item && typeof item === "object" && !Array.isArray(item));
    if (allObjects) {
      return (
        <div className="grid gap-2 sm:grid-cols-2">
          {(value as Record<string, unknown>[]).map((obj, idx) => (
            <div key={idx} className="rounded-lg border bg-muted/30 p-2.5 text-xs">
              <GenericObjectGrid obj={obj} zh={zh} />
            </div>
          ))}
        </div>
      );
    }
    return (
      <div className="flex flex-wrap gap-1.5">
        {value.map((item, idx) => (
          <Badge key={idx} variant="secondary" className="wrap-anywhere font-normal">
            <GenericValue value={item} zh={zh} />
          </Badge>
        ))}
      </div>
    );
  }
  if (typeof value === "object") {
    return (
      <div className="rounded-lg border bg-muted/25 p-2.5 text-xs">
        <GenericObjectGrid obj={value as Record<string, unknown>} zh={zh} />
      </div>
    );
  }
  return <span className="wrap-anywhere">{formatResearchValue(value)}</span>;
}

function GenericObjectGrid({ obj, zh }: { obj: Record<string, unknown>; zh: boolean }) {
  const entries = Object.entries(obj).filter(([k]) => k !== "evidence");
  return (
    <dl className="grid gap-x-3 gap-y-1.5 sm:grid-cols-[minmax(90px,auto)_1fr]">
      {entries.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="font-medium text-muted-foreground text-xs">{k}</dt>
          <dd className="min-w-0 text-xs">
            <GenericValue value={v} zh={zh} />
          </dd>
        </div>
      ))}
    </dl>
  );
}

function GenericRecordsViewer({
  records,
  recordKey,
  zh,
}: {
  records: Record<string, unknown>[];
  recordKey?: string;
  zh: boolean;
}) {
  const t = (a: string, b: string) => (zh ? a : b);
  const [query, setQuery] = useState("");
  const [viewMode, setViewMode] = useState<"cards" | "table">("cards");
  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return records;
    return records.filter((rec) => JSON.stringify(rec).toLowerCase().includes(q));
  }, [records, query]);
  const paged = usePagedItems(filtered, `${records.length}-${query}`);
  const tableColumns = useMemo(() => {
    const cols: string[] = [];
    for (const rec of records.slice(0, 10)) {
      for (const k of Object.keys(rec)) {
        if (k !== "evidence" && !cols.includes(k) && cols.length < 8) cols.push(k);
      }
    }
    return cols;
  }, [records]);

  return (
    <ModuleBlock title={t(`结构化记录（${records.length} 条）`, `Structured records (${records.length})`)}>
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-2">
          <Input
            className="min-w-[180px] flex-1"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t("搜索记录中的任意字段、链接或关键词…", "Search any field, URL, or keyword…")}
          />
          <div className="flex rounded-md border p-0.5">
            <Button
              type="button"
              size="sm"
              variant={viewMode === "cards" ? "secondary" : "ghost"}
              className="h-7 px-2"
              onClick={() => setViewMode("cards")}
            >
              <LayoutGrid className="size-3.5" />
              {t("卡片", "Cards")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant={viewMode === "table" ? "secondary" : "ghost"}
              className="h-7 px-2"
              onClick={() => setViewMode("table")}
            >
              <TableIcon className="size-3.5" />
              {t("表格", "Table")}
            </Button>
          </div>
        </div>

        {filtered.length === 0 ? (
          <p className="text-muted-foreground text-xs">{t("没有匹配的记录", "No matching records")}</p>
        ) : viewMode === "cards" ? (
          <div className="space-y-3">
            {paged.items.map((rec, idx) => {
              const fallback =
                recordKey && rec[recordKey] != null ? String(rec[recordKey]) : `#${paged.page * 10 + idx + 1}`;
              const title = inferRecordTitle(rec, fallback);
              return (
                <article
                  key={idx}
                  className="space-y-2.5 rounded-xl border bg-background/90 p-4 shadow-xs dark:bg-background/45"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <h4 className="wrap-anywhere font-semibold text-sm">{title}</h4>
                    {recordKey && rec[recordKey] != null && (
                      <Badge variant="outline" className="font-mono text-[11px]">
                        {String(rec[recordKey])}
                      </Badge>
                    )}
                  </div>
                  <GenericObjectGrid obj={rec} zh={zh} />
                </article>
              );
            })}
          </div>
        ) : (
          <div className="overflow-x-auto rounded-lg border bg-background/90">
            <table className="w-full text-left text-xs">
              <thead className="border-b bg-muted/50">
                <tr>
                  {tableColumns.map((col) => (
                    <th key={col} className="whitespace-nowrap px-3 py-2 font-medium text-muted-foreground">
                      {col}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody className="divide-y">
                {paged.items.map((rec, idx) => (
                  <tr key={idx}>
                    {tableColumns.map((col) => (
                      <td key={col} className="max-w-xs px-3 py-2 align-top">
                        <GenericValue value={rec[col]} zh={zh} />
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <ListPager page={paged.page} pages={paged.pages} total={paged.total} onPage={paged.setPage} />
      </div>
    </ModuleBlock>
  );
}

function ResearchDiffCard({
  item,
  zh,
  onOpenDetail,
}: {
  item: ResearchDiffItem;
  zh: boolean;
  onOpenDetail: () => void;
}) {
  const t = (a: string, b: string) => (zh ? a : b);
  const tone = diffKindTone(item.kind);
  return (
    <article className="min-w-0 space-y-2 rounded-xl border border-background/70 bg-background/85 p-3.5 shadow-xs dark:border-white/10 dark:bg-background/45">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 flex-1 space-y-0.5">
          <div className="flex flex-wrap items-center gap-2">
            <span className="wrap-anywhere font-semibold text-sm">{item.title ?? item.key}</span>
            <Badge variant="outline" className={DIFF_TONE_BADGE[tone]}>
              {changeLabel(item.kind, zh)}
            </Badge>
          </div>
          {item.title && item.title !== item.key && (
            <p className="font-mono text-muted-foreground text-xs">{item.key}</p>
          )}
        </div>
        <Button type="button" variant="ghost" size="sm" className="h-7 gap-1 px-2 text-xs" onClick={onOpenDetail}>
          <Info className="size-3.5" />
          {t("详情", "Details")}
        </Button>
      </div>
      {!!item.field_changes?.length && (
        <ul className="space-y-1 rounded-lg bg-muted/35 p-2.5 text-xs">
          {item.field_changes.slice(0, 6).map((fc) => (
            <li key={fc.field} className="flex flex-wrap items-center gap-1.5">
              <span className="font-medium text-muted-foreground">{fc.field}:</span>
              <span className="wrap-anywhere text-muted-foreground">{formatResearchValue(fc.old_value)}</span>
              <ArrowRight className="size-3 shrink-0 text-muted-foreground/70" />
              <span className="wrap-anywhere font-medium text-foreground">
                <GenericValue value={fc.new_value} zh={zh} />
              </span>
            </li>
          ))}
        </ul>
      )}
    </article>
  );
}

function ResearchDiffDetailDialog({
  item,
  open,
  onOpenChange,
  zh,
}: {
  item: ResearchDiffItem | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  zh: boolean;
}) {
  const t = (a: string, b: string) => (zh ? a : b);
  if (!item) return null;
  const tone = diffKindTone(item.kind);
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-3xl" dismissOnOutsideClick>
        <DialogHeader>
          <div className="flex flex-wrap items-center gap-2 pr-8">
            <DialogTitle className="min-w-0 leading-snug">{item.title || item.key}</DialogTitle>
            <Badge variant="outline" className={DIFF_TONE_BADGE[tone]}>
              {changeLabel(item.kind, zh)}
            </Badge>
          </div>
          <DialogDescription className="font-mono text-xs">{item.key}</DialogDescription>
        </DialogHeader>
        <div className="grid gap-4 md:grid-cols-2">
          {item.old_record && (
            <div className="space-y-1.5 rounded-lg border p-3">
              <h3 className="font-medium text-muted-foreground text-xs">{t("上期记录", "Previous record")}</h3>
              <GenericObjectGrid obj={item.old_record} zh={zh} />
            </div>
          )}
          {item.new_record && (
            <div className="space-y-1.5 rounded-lg border p-3">
              <h3 className="font-medium text-muted-foreground text-xs">{t("本期记录", "Current record")}</h3>
              <GenericObjectGrid obj={item.new_record} zh={zh} />
            </div>
          )}
        </div>
        <DialogFooter showCloseButton />
      </DialogContent>
    </Dialog>
  );
}

function DeleteResearchSeries({
  project,
  series,
  periods,
  onDeleted,
}: {
  project: string;
  series: Series;
  periods: Period[];
  onDeleted: () => void;
}) {
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [blockers, setBlockers] = useState<number[]>([]);
  const running = periods.filter((period) => period.task_status === "open" && period.exploration_id);
  const blocked = running.length > 0 || blockers.length > 0;
  const runningIds = blockers.length > 0 ? blockers : running.map((period) => period.exploration_id as number);
  async function remove() {
    if (busy || blocked) return;
    setBusy(true);
    setError("");
    try {
      await runtimeMutate(`/api/v1/projects/${project}/research/${series.id}`, undefined, "DELETE");
      setOpen(false);
      onDeleted();
    } catch (err) {
      if (err instanceof RuntimeAPIError && err.code === "task_running") {
        setBlockers((err.blockers ?? []).map((item) => item.task_id));
        setBusy(false);
        return;
      }
      if (err instanceof RuntimeAPIError && err.status === 404) {
        setOpen(false);
        onDeleted();
        return;
      }
      setError(t("删除失败，请稍后重试。", "Could not delete. Please try again."));
      setBusy(false);
    }
  }
  return (
    <AlertDialog
      open={open}
      onOpenChange={(value) => {
        if (!busy) {
          setOpen(value);
          setError("");
          setBlockers([]);
        }
      }}
    >
      <AlertDialogTrigger asChild>
        <Button type="button" size="sm" variant="destructive">
          <Trash2 />
          {t("删除连续研究", "Delete research")}
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle className="wrap-anywhere">
            {t(`删除连续研究「${series.title}」？`, `Delete research “${series.title}”?`)}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {blocked
              ? t(
                  "该研究有进行中的任务，请先手动终止以下任务，再删除连续研究。",
                  "Stop the following tasks before deleting this research series.",
                )
              : t(
                  "将永久删除该连续研究的期次、成果版本、记录和周期计划。已创建的任务会保留在任务列表中。此操作无法撤销。",
                  "This permanently deletes the series, its periods, result versions, and schedule. Created tasks stay in the task list. This cannot be undone.",
                )}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {blocked && (
          <ul className="max-h-[40vh] space-y-2 overflow-y-auto text-sm">
            {runningIds.map((taskId) => (
              <li key={taskId}>
                <Link className="text-primary underline" href={`/tasks/?project=${project}&id=${taskId}`}>
                  {t(`查看任务 #${taskId}`, `View task #${taskId}`)}
                </Link>
              </li>
            ))}
          </ul>
        )}
        {error && (
          <p role="alert" className="text-destructive text-sm">
            {error}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>{t("取消", "Cancel")}</AlertDialogCancel>
          {!blocked && (
            <Button variant="destructive" disabled={busy} onClick={() => void remove()}>
              {busy ? t("正在删除…", "Deleting…") : t("确认删除", "Confirm deletion")}
            </Button>
          )}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

function latestVersionRevisionKey(versions: Version[]) {
  const last = versions.at(-1);
  return last ? `${last.id}-${last.status}` : "none";
}

function FirstPeriodStatus({
  project,
  first,
  result,
  advancementMode,
  configHref,
  review,
}: {
  project: string;
  first: Period;
  result?: Version;
  advancementMode?: string;
  configHref: string;
  review: () => void;
}) {
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const state = first.task_status ?? "";
  const blocked = result?.baseline_blockers ?? [];
  const isManual = advancementMode === "manual";
  const ready = isManual && state === "achieved" && (result?.status === "validated" || result?.status === "accepted");
  const action = ready
    ? result?.status === "accepted"
      ? t("核对后将本期设为对比基准。", "Review and set the baseline.")
      : t("先验收本期成果，再将本期设为对比基准。", "Accept this result, then set it as the baseline.")
    : !isManual
      ? t(
          "自动推进模式：本期任务达成并通过校验后，将自动生效并激活后续周期计划。",
          "Auto-advance mode: once period 1 validates and completes, it advances automatically and activates schedules.",
        )
      : state === "paused"
        ? t("请先恢复任务。", "Resume the task first.")
        : t(
            "任务达成并通过校验后，才能验收并确认对比基准。",
            "Complete the task and validate the result before accepting and confirming the baseline.",
          );
  return (
    <section className="space-y-2 rounded-xl border border-amber-200/80 bg-amber-50/80 p-4 text-sm shadow-xs sm:p-5 dark:border-amber-400/25 dark:bg-amber-500/10">
      <h2 className="font-medium">
        {t("第一期", "First period")} · {t("任务", "Task")} #{first.exploration_id} · {taskStatusLabel(state, zh)} ·{" "}
        {result
          ? `V${result.id} ${researchStatusLabel(result.status, zh)}`
          : t("当前修订尚未提交成果", "No result for this revision")}
      </h2>
      <p>{action}</p>
      {blocked.length > 0 && (
        <div className="space-y-1 text-amber-800 dark:text-amber-300">
          <p>
            {t(
              `有 ${blocked.length} 项校验问题。可在「研究配置与来源」中调整来源类型/豁免并重校验，或让 Agent 修正后重新提交。`,
              `${blocked.length} validation issues. Adjust source configuration or ask the agent to resubmit.`,
            )}
          </p>
          <ul className="list-disc pl-5">
            {blocked.slice(0, 3).map((i) => (
              <li className="wrap-anywhere" key={`${i.path}-${i.code}-${i.message}`}>
                {issueLabel(i, zh)}
              </li>
            ))}
          </ul>
        </div>
      )}
      <div className="flex flex-wrap items-center gap-4">
        {ready && (
          <Button size="sm" onClick={review}>
            {t("去核对第一期成果", "Review first result")}
          </Button>
        )}
        {first.exploration_id && (
          <Link className="underline" href={`/tasks/?project=${project}&id=${first.exploration_id}`}>
            {t("打开第一期任务", "Open first task")}
          </Link>
        )}
        {blocked.length > 0 && (
          <Link className="underline" href={configHref}>
            {t("前往研究配置与来源", "Open scope & sources")}
          </Link>
        )}
      </div>
    </section>
  );
}
