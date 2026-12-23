"use client";

import { Suspense, useCallback, useEffect, useMemo, useState } from "react";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";

import { ArrowRight, ChevronRight, GitCompare, History, Info, Trash2 } from "lucide-react";

import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import { BackButton, ListPager, ModuleBlock, ModuleCard, usePagedItems } from "@/components/console/detail-layout";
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
import type { Interval, Week } from "@/lib/research-brief";
import {
  caliberFieldLabel,
  changeLabel,
  diffKindTone,
  filterResearchDiffItems,
  formatResearchDelta,
  formatResearchReceipts,
  formatResearchValue,
  hasResearchDiffDetails,
  isLongResearchValue,
  issueLabel,
  paginateResearchDiffItems,
  type ResearchCaliberChange,
  type ResearchDiffItem,
  type ResearchDiffTone,
  type ResearchIssue,
  researchStatusLabel,
  researchValueLines,
} from "@/lib/research-diff";
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

import { ResearchAutomation } from "./automation";
import { ResearchCreator } from "./create";

const RESEARCH_LIST_PAGE_SIZE = 10;

type Series = { id: number; title: string; baseline_version_id?: number; created_at?: string };
type SeriesSummary = { periods: Period[]; versions: Version[] };
type Period = {
  id: number;
  period_no: number;
  task_status?: string;
  task_revision?: number;
  frozen_input?: { weekly?: Week; interval?: Interval };
  exploration_id?: number;
  source_version_id?: number;
  previous_baseline_version_id?: number;
  status: string;
};
type Version = {
  id: number;
  period_id: number;
  revision: number;
  created_at: string;
  report?: string;
  status: string;
  exploration_id?: number;
  baseline_blockers?: ResearchIssue[];
};
type Diff = {
  summary: Record<string, number>;
  items: ResearchDiffItem[];
  checks?: { source_id: string; checked_at: string; status: string; receipt_id?: number; reason?: string }[];
};

function ResearchView() {
  const { projectId } = useConsoleContext();
  const params = useSearchParams();
  const router = useRouter();
  const urlProject = params.get("project");
  useEffect(() => {
    if (!projectId || !urlProject || urlProject === projectId) return;
    router.replace(`/research/?project=${encodeURIComponent(projectId)}`);
  }, [projectId, router, urlProject]);
  if (!projectId) return <EmptyDomain />;
  return <ResearchPageInner key={`${projectId}-${params.toString()}`} projectId={projectId} />;
}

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

function ResearchPageInner({ projectId }: { projectId: string }) {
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
  const urlProject = params.get("project");
  const seriesId = !urlProject || urlProject === projectId ? Number(params.get("series") || 0) : 0;
  const view = params.get("view");
  const mode = !seriesId
    ? "list"
    : view === "history"
      ? "history"
      : view === "results" || params.has("to") || params.has("from")
        ? "results"
        : "overview";
  const [creating, setCreating] = useState(false);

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
    if (!current || current.baseline_version_id || creating || busy) return;
    const timer = setInterval(() => {
      if (!document.hidden)
        void load().catch(() => setError(zh ? "读取研究失败，请刷新" : "Refresh to reload research."));
    }, 30000);
    return () => clearInterval(timer);
  }, [current, creating, busy, load, zh]);
  const items = useMemo(() => filterResearchDiffItems(diff?.items ?? [], filter, kind), [diff, filter, kind]);
  const paged = useMemo(() => paginateResearchDiffItems(items, page), [items, page]);
  const historyPeriods = useMemo(() => periods.slice().reverse(), [periods]);
  const pagedHistory = usePagedItems(historyPeriods, `${seriesId}-${historyPeriods.length}`);
  const listPages = Math.max(1, Math.ceil(listTotal / RESEARCH_LIST_PAGE_SIZE) || 1);
  const base = `/research/?project=${projectId}&series=${current?.id}`;
  const first = periods[0];
  const latestPeriod = periods.at(-1);
  const firstResult = versions.findLast((v) => v.period_id === first?.id && v.revision === first.task_revision);
  const selectedVersion = versions.find((v) => String(v.id) === to);
  const selectedPeriod = periods.find((p) => p.id === selectedVersion?.period_id);
  const confirmedCount = versions.filter((v) => v.status === "confirmed").length;
  const readyForReview =
    selectedPeriod?.task_status === "achieved" && selectedPeriod.task_revision === selectedVersion?.revision;
  function label(v: Version) {
    const no = periods.find((p) => p.id === v.period_id)?.period_no;
    const state =
      v.id === current?.baseline_version_id
        ? t("对比基准", "Baseline")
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
      setError(
        t("对比基准或来源可能已变更，请刷新后核对最新成果。", "Check the latest baseline and source, then refresh."),
      );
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
          {(listTotal === 0 || creating) && <ResearchCreator project={projectId} />}
          {listTotal > 0 && (
            <ModuleCard tone="violet" title={t("研究任务", "Research series")}>
              <ul className="space-y-2">
                {series.map((item) => {
                  const summary = summaries[item.id];
                  const last = summary?.periods.at(-1);
                  const meta: string[] = [];
                  if (summary) {
                    meta.push(t(`共 ${summary.periods.length} 期`, `${summary.periods.length} periods`));
                    if (last) {
                      meta.push(t(`最新第 ${last.period_no} 期`, `Latest period ${last.period_no}`));
                      if (last.task_status) meta.push(taskStatusLabel(last.task_status, zh));
                    }
                  }
                  meta.push(
                    item.baseline_version_id
                      ? t(`对比基准 V${item.baseline_version_id}`, `Baseline V${item.baseline_version_id}`)
                      : t("尚未设置对比基准", "No baseline yet"),
                  );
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
                          <p className="wrap-anywhere font-medium text-sm">{item.title}</p>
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
      {loaded && current && mode === "overview" && (
        <>
          <div className="space-y-2">
            <BackButton href={`/research/?project=${projectId}`}>
              {t("返回连续研究列表", "Back to research series")}
            </BackButton>
            <div className="flex flex-wrap items-start justify-between gap-3">
              <h1 className="font-semibold text-xl">{current.title}</h1>
              <DeleteResearchSeries
                project={projectId}
                series={current}
                periods={periods}
                onDeleted={() => router.push(`/research/?project=${projectId}`)}
              />
            </div>
          </div>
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
              <ModuleBlock title={t("对比基准", "Baseline")}>
                <p className="font-medium">
                  {current.baseline_version_id ? `V${current.baseline_version_id}` : t("未设置", "Not set")}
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
          {current.baseline_version_id ? (
            <ModuleCard tone="emerald" title={t("当前对比基准", "Current baseline")}>
              <div className="flex flex-wrap items-center justify-between gap-3 text-sm">
                <p className="text-muted-foreground">
                  {t(
                    `当前对比基准为 V${current.baseline_version_id}，可在下方周期研究计划中立即执行或设置定时运行。`,
                    `V${current.baseline_version_id} is your baseline. Run manually or set up recurring runs in the schedule below.`,
                  )}
                </p>
                <Link
                  href={`${base}&view=results&to=${current.baseline_version_id}`}
                  className="shrink-0 font-medium underline"
                >
                  {t("查看基准成果", "View baseline")}
                </Link>
              </div>
            </ModuleCard>
          ) : (
            first && (
              <FirstPeriodStatus
                project={projectId}
                first={first}
                result={firstResult}
                review={() => {
                  if (firstResult) router.push(`${base}&view=results&to=${firstResult.id}`);
                }}
              />
            )
          )}
          <ResearchAutomation
            key={`${projectId}-${current.id}-${current.baseline_version_id ?? 0}`}
            project={projectId}
            series={current.id}
            baseline={current.baseline_version_id}
            suggested={periods[0]?.frozen_input?.interval ?? periods[0]?.frozen_input?.weekly}
            confirmed={versions.filter((v) => v.status === "confirmed").map((v) => ({ id: v.id, label: label(v) }))}
          />
          <ModuleCard tone="violet" title={t("继续查看", "Continue")}>
            <div className="grid gap-3 sm:grid-cols-2">
              <Link
                href={`${base}&view=history`}
                className="flex items-start gap-3 rounded-lg border border-background/70 bg-background/75 p-4 transition-colors hover:bg-background dark:border-white/10 dark:bg-background/40"
              >
                <History className="mt-0.5 size-5 shrink-0 text-muted-foreground" />
                <div className="min-w-0 space-y-1">
                  <p className="font-medium text-sm">{t("研究历史", "Research history")}</p>
                  <p className="text-muted-foreground text-xs">
                    {t(
                      `共 ${periods.length} 期，查看每期任务与成果版本`,
                      `${periods.length} periods — browse tasks and result versions`,
                    )}
                  </p>
                </div>
                <ChevronRight className="ml-auto size-4 shrink-0 self-center text-muted-foreground" />
              </Link>
              {versions.length > 0 ? (
                <Link
                  href={`${base}&view=results`}
                  className="flex items-start gap-3 rounded-lg border border-background/70 bg-background/75 p-4 transition-colors hover:bg-background dark:border-white/10 dark:bg-background/40"
                >
                  <GitCompare className="mt-0.5 size-5 shrink-0 text-muted-foreground" />
                  <div className="min-w-0 space-y-1">
                    <p className="font-medium text-sm">{t("查看成果与对比变化", "Review and compare results")}</p>
                    <p className="text-muted-foreground text-xs">
                      {t(
                        `${versions.length} 个成果版本，阅读报告、验收并对比两期差异`,
                        `${versions.length} versions — read reports, accept and compare changes`,
                      )}
                    </p>
                  </div>
                  <ChevronRight className="ml-auto size-4 shrink-0 self-center text-muted-foreground" />
                </Link>
              ) : (
                <div className="flex items-start gap-3 rounded-lg border p-4 opacity-60">
                  <GitCompare className="mt-0.5 size-5 shrink-0 text-muted-foreground" />
                  <div className="min-w-0 space-y-1">
                    <p className="font-medium text-sm">{t("查看成果与对比变化", "Review and compare results")}</p>
                    <p className="text-muted-foreground text-xs">{t("暂无成果", "No results yet")}</p>
                  </div>
                </div>
              )}
            </div>
          </ModuleCard>
        </>
      )}
      {loaded && current && mode === "history" && (
        <>
          <div className="space-y-2">
            <BackButton href={base}>{t(`返回 ${current.title}`, `Back to ${current.title}`)}</BackButton>
            <h2 className="font-semibold text-xl">
              {t("研究历史", "Research history")} · {periods.length}
            </h2>
          </div>
          {periods.length === 0 ? (
            <p className="text-muted-foreground text-sm">{t("暂无期次", "No periods yet")}</p>
          ) : (
            <ModuleCard tone="indigo" title={t("期次记录", "Period records")}>
              <ol className="space-y-2 text-sm">
                {pagedHistory.items.map((period) => {
                  const periodVersions = versions.filter((item) => item.period_id === period.id);
                  return (
                    <li
                      key={period.id}
                      className="rounded-lg border border-background/70 bg-background/75 p-3 dark:border-white/10 dark:bg-background/40"
                    >
                      <ModuleBlock title={`${t("第", "Period")} ${period.period_no}`}>
                        {period.exploration_id ? (
                          <p>
                            <Link
                              className="underline"
                              href={`/tasks/?project=${projectId}&id=${period.exploration_id}`}
                            >
                              {t("任务", "Task")} #{period.exploration_id}
                            </Link>
                            {period.source_version_id
                              ? ` · ${t("来源版本", "Source")} #${period.source_version_id}`
                              : ""}
                          </p>
                        ) : (
                          period.source_version_id && (
                            <p>
                              {t("来源版本", "Source")} #{period.source_version_id}
                            </p>
                          )
                        )}
                        {periodVersions.map((version) => {
                          const resultHref =
                            `${base}&view=results&to=${version.id}` +
                            (period.previous_baseline_version_id ? `&from=${period.previous_baseline_version_id}` : "");
                          return (
                            <p key={version.id}>
                              {t("成果版本", "Result")}{" "}
                              <Link className="underline" href={resultHref}>
                                V{version.id}
                              </Link>{" "}
                              ·{" "}
                              {version.id === current?.baseline_version_id
                                ? t("对比基准", "Baseline")
                                : version.status === "confirmed"
                                  ? t("已确认", "Confirmed")
                                  : researchStatusLabel(version.status, zh)}
                              {!!version.baseline_blockers?.length &&
                                ` · ${t("阻塞", "Blocked")}: ${version.baseline_blockers
                                  .slice(0, 5)
                                  .map((item) => issueLabel(item, zh))
                                  .join(" · ")}`}
                            </p>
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
          )}
        </>
      )}
      {loaded && current && mode === "results" && (
        <>
          <div className="space-y-2">
            <BackButton href={base}>{t(`返回 ${current.title}`, `Back to ${current.title}`)}</BackButton>
          </div>
          {versions.length === 0 ? (
            <p className="text-muted-foreground text-sm">{t("暂无成果", "No results yet")}</p>
          ) : (
            <ModuleCard id="research-results" tone="teal" title={t("查看成果与对比变化", "Review and compare results")}>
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
              {from && from === to && (
                <p>{t("请选择两个不同版本查看变化。", "Choose different versions to see changes.")}</p>
              )}
              {selectedVersion?.report && (
                <ModuleBlock title={t("本期报告", "Period report")}>
                  <details key={`report-${to}`}>
                    <summary className="cursor-pointer font-medium">{t("阅读本期报告", "Read report")}</summary>
                    <div className="mt-2">
                      <MarkdownFileView
                        path={t("本期报告.md", "report.md")}
                        text={selectedVersion.report}
                        partial={false}
                      >
                        <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-words rounded bg-muted p-3 text-sm">
                          {selectedVersion.report}
                        </pre>
                      </MarkdownFileView>
                    </div>
                  </details>
                </ModuleBlock>
              )}
              {canReject && !readyForReview && (
                <p className="text-muted-foreground text-sm">
                  {t(
                    "验收和确认基准需要任务已达成，且成果属于当前修订。",
                    "Review requires a completed task and a result from its current revision.",
                  )}
                </p>
              )}
              <div className="flex flex-wrap gap-2">
                {selectedVersion?.status === "validated" && (
                  <Button disabled={busy || !readyForReview} onClick={accept}>
                    {t("验收本期成果", "Accept this version")}
                  </Button>
                )}
                {selectedVersion?.status === "accepted" && (
                  <Button disabled={busy || !readyForReview} onClick={confirm}>
                    {t("将本期设为对比基准", "Set as baseline")}
                  </Button>
                )}
                {canReject && (
                  <>
                    <Button variant="outline" disabled={busy} onClick={() => reject(true)}>
                      {t("要求返工", "Request rework")}
                    </Button>
                    <Button variant="ghost" disabled={busy} onClick={() => reject(false)}>
                      {t("拒绝并保留原基准", "Reject and keep baseline")}
                    </Button>
                  </>
                )}
              </div>
              {to && (
                <div className="flex flex-wrap items-center gap-3">
                  <a className="underline" href={`/api/v1/projects/${projectId}/research/versions/${to}/report`}>
                    {t("下载 Markdown", "Download Markdown")}
                  </a>
                </div>
              )}
            </ModuleCard>
          )}
          {diff && (
            <ModuleCard tone="amber" title={t("对比变化", "Compared changes")}>
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <span className="inline-flex items-center gap-1.5 rounded-full border border-amber-300/80 bg-amber-100/80 px-2.5 py-1 font-semibold text-amber-900 dark:border-amber-400/35 dark:bg-amber-500/20 dark:text-amber-200">
                  <span>{t("变化", "Changed")}</span>
                  <span className="tabular-nums">{diff.summary.changed ?? 0}</span>
                </span>
                <span className="inline-flex items-center gap-1.5 rounded-full border border-border/60 bg-background/60 px-2.5 py-1 text-muted-foreground dark:bg-background/30">
                  <span>{t("未核实", "Unverified")}</span>
                  <span className="font-medium tabular-nums">{diff.summary.unverified ?? 0}</span>
                </span>
                <span className="inline-flex items-center gap-1.5 rounded-full border border-border/60 bg-background/60 px-2.5 py-1 text-muted-foreground dark:bg-background/30">
                  <span>{t("已核实无变化", "Verified unchanged")}</span>
                  <span className="font-medium tabular-nums">{diff.summary.unchanged ?? 0}</span>
                </span>
                {(diff.summary.caliber ?? 0) > 0 && (
                  <span className="inline-flex items-center gap-1.5 rounded-full border border-amber-300/80 bg-amber-100/80 px-2.5 py-1 font-semibold text-amber-900 dark:border-amber-400/35 dark:bg-amber-500/20 dark:text-amber-200">
                    <span>{t("口径变化", "Caliber changed")}</span>
                    <span className="tabular-nums">{diff.summary.caliber}</span>
                  </span>
                )}
                {(diff.summary.added ?? 0) > 0 && (
                  <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-300/80 bg-emerald-100/80 px-2.5 py-1 font-semibold text-emerald-800 dark:border-emerald-400/35 dark:bg-emerald-500/20 dark:text-emerald-200">
                    <span>{t("新增", "Added")}</span>
                    <span className="tabular-nums">{diff.summary.added}</span>
                  </span>
                )}
                {(diff.summary.removed ?? 0) > 0 && (
                  <span className="inline-flex items-center gap-1.5 rounded-full border border-rose-300/80 bg-rose-100/80 px-2.5 py-1 font-semibold text-rose-800 dark:border-rose-400/35 dark:bg-rose-500/20 dark:text-rose-200">
                    <span>{t("移除", "Removed")}</span>
                    <span className="tabular-nums">{diff.summary.removed}</span>
                  </span>
                )}
              </div>
              {!!diff.checks?.length && (
                <details className="group rounded-lg border border-border/60 bg-background/60 px-3 py-2 text-xs dark:bg-background/30">
                  <summary className="flex cursor-pointer list-none items-center gap-1.5 text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
                    <ChevronRight className="size-3.5 shrink-0 transition-transform group-open:rotate-90" />
                    <span>
                      {t(`来源核查记录（${diff.checks.length} 条）`, `Source checks (${diff.checks.length})`)}
                    </span>
                  </summary>
                  <ul className="mt-2.5 list-disc space-y-1 border-border/60 border-t pt-2 pl-5 text-muted-foreground">
                    {diff.checks.map((check) => (
                      <li key={`${check.source_id}-${check.checked_at}`} className="wrap-anywhere">
                        {check.source_id} · {check.checked_at} · {check.status}
                        {check.receipt_id ? ` · ${t("回执", "Receipt")} #${check.receipt_id}` : ""}
                        {check.reason ? ` · ${check.reason}` : ""}
                      </li>
                    ))}
                  </ul>
                </details>
              )}
              <div className="flex flex-col gap-2 sm:flex-row">
                <Input
                  className="min-w-0 flex-1"
                  value={filter}
                  onChange={(e) => {
                    setFilter(e.target.value);
                    setPage(0);
                  }}
                  placeholder={t("按研究对象或关注内容筛选", "Filter by subject or measure")}
                />
                <select
                  aria-label={t("变化类型", "Change kind")}
                  className={`${selector} sm:w-52 sm:shrink-0`}
                  value={kind}
                  onChange={(e) => {
                    setKind(e.target.value);
                    setPage(0);
                  }}
                >
                  <option value="">{t("全部变化类型", "All change types")}</option>
                  {Array.from(new Set(diff.items.map((v) => v.kind))).map((k) => (
                    <option key={k} value={k}>
                      {changeLabel(k, zh)}
                    </option>
                  ))}
                </select>
              </div>
              {!items.length && <p>{t("没有匹配的差异项", "No matching differences")}</p>}
              {!!items.length && (
                <p className="text-muted-foreground text-xs">
                  {t(`共 ${items.length} 项`, `${items.length} items`)}
                  {paged.pages > 1 ? ` · ${paged.page + 1} / ${paged.pages}` : ""}
                </p>
              )}
              <div className="space-y-2.5">
                {paged.items.map((item) => (
                  <ResearchDiffCard
                    key={`${item.product_id}-${item.metric_id}-${item.kind}`}
                    item={item}
                    zh={zh}
                    onOpenDetail={() => setDetailItem(item)}
                  />
                ))}
              </div>
              <ListPager page={paged.page} pages={paged.pages} total={paged.total} onPage={setPage} />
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

const DIFF_TONE_BORDER: Record<ResearchDiffTone, string> = {
  positive: "border-l-emerald-500/80",
  negative: "border-l-rose-500/80",
  changed: "border-l-amber-500/80",
  warning: "border-l-orange-500/80",
  neutral: "border-l-muted-foreground/35",
};

function ResearchDiffTitle({ item }: { item: ResearchDiffItem }) {
  const productLabel = item.product_name ?? item.product_id;
  const metricLabel = item.metric_id ? (item.metric_name ?? item.metric_id) : undefined;
  return (
    <span className="wrap-anywhere min-w-0 font-semibold text-[15px] text-foreground leading-snug sm:text-base">
      {productLabel}
      {metricLabel && (
        <>
          <span className="mx-1.5 font-normal text-muted-foreground/70">/</span>
          {metricLabel}
        </>
      )}
    </span>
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
  const showDetail = hasResearchDiffDetails(item);
  return (
    <article className="min-w-0 space-y-2.5 rounded-xl border border-background/70 bg-background/85 p-3.5 shadow-xs transition-colors sm:p-4 dark:border-white/10 dark:bg-background/45">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
          <ResearchDiffTitle item={item} />
          <Badge variant="outline" className={DIFF_TONE_BADGE[tone]}>
            {changeLabel(item.kind, zh)}
          </Badge>
        </div>
        {showDetail && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="h-7 shrink-0 gap-1 px-2 text-muted-foreground text-xs hover:text-foreground"
            onClick={onOpenDetail}
          >
            <Info className="size-3.5" />
            {t("详情", "Details")}
          </Button>
        )}
      </div>
      {item.kind === "caliber" && (
        <ResearchCaliberChanges changes={item.caliber_changes} reason={item.reason} zh={zh} />
      )}
      <ResearchDiffValues
        oldValue={item.old_value}
        newValue={item.new_value}
        absolute={item.absolute}
        percent={item.percent}
        tone={tone}
        zh={zh}
      />
    </article>
  );
}

function ResearchCaliberChanges({
  changes,
  reason,
  zh,
}: {
  changes?: ResearchCaliberChange[];
  reason?: string;
  zh: boolean;
}) {
  const t = (a: string, b: string) => (zh ? a : b);
  if (changes?.length) {
    return (
      <div className="min-w-0 space-y-1.5 rounded-lg border border-amber-300/60 border-l-2 border-l-amber-500/80 bg-amber-50/70 px-3 py-2 text-xs dark:border-amber-400/25 dark:bg-amber-500/10">
        <p className="font-medium text-amber-900 dark:text-amber-200">{t("口径变化明细", "Caliber changes")}</p>
        <ul className="space-y-1">
          {changes.map((change) => (
            <li key={change.field} className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-foreground">
              <span className="font-medium text-amber-900/90 dark:text-amber-200/90">
                {caliberFieldLabel(change.field, zh)}:
              </span>
              <span className="wrap-anywhere text-muted-foreground">{change.old || "—"}</span>
              <ArrowRight className="size-3 shrink-0 text-muted-foreground/70" aria-hidden="true" />
              <span className="wrap-anywhere font-semibold text-foreground">{change.new || "—"}</span>
            </li>
          ))}
        </ul>
      </div>
    );
  }
  if (!reason) return null;
  return (
    <div className="min-w-0 rounded-lg border border-amber-300/60 border-l-2 border-l-amber-500/80 bg-amber-50/70 px-3 py-2 text-amber-900 text-xs dark:border-amber-400/25 dark:bg-amber-500/10 dark:text-amber-200">
      <p className="wrap-anywhere whitespace-pre-wrap">{reason}</p>
    </div>
  );
}

function ResearchDiffValues({
  oldValue,
  newValue,
  absolute,
  percent,
  tone = "neutral",
  expanded = false,
  zh,
}: {
  oldValue: unknown;
  newValue: unknown;
  absolute?: string;
  percent?: string;
  tone?: ResearchDiffTone;
  expanded?: boolean;
  zh: boolean;
}) {
  const oldText = formatResearchValue(oldValue);
  const newText = formatResearchValue(newValue);
  const same = oldText === newText;
  const long = isLongResearchValue(oldText) || isLongResearchValue(newText);
  const deltaText = formatResearchDelta(absolute, percent);
  const deltaBadge = deltaText ? (
    <span
      className={`inline-flex shrink-0 items-center rounded-md border px-2 py-0.5 font-semibold text-xs tabular-nums ${DIFF_TONE_BADGE[tone]}`}
    >
      {deltaText}
    </span>
  ) : null;
  const containerClass = `min-w-0 rounded-lg border-l-2 bg-muted/35 px-3.5 py-2.5 dark:bg-muted/25 ${DIFF_TONE_BORDER[tone]}`;

  if (!long) {
    return (
      <div className={containerClass}>
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5">
          {same ? (
            <span className="wrap-anywhere font-medium text-[15px] text-foreground tabular-nums">{oldText}</span>
          ) : (
            <>
              <span className="wrap-anywhere text-muted-foreground text-sm tabular-nums">{oldText}</span>
              <ArrowRight className="size-3.5 shrink-0 text-muted-foreground/70" aria-hidden="true" />
              <span className="wrap-anywhere font-semibold text-base text-foreground tabular-nums">{newText}</span>
            </>
          )}
          {deltaBadge}
        </div>
      </div>
    );
  }
  return (
    <div className={`space-y-2 ${containerClass}`}>
      {deltaBadge && <div>{deltaBadge}</div>}
      {same ? (
        <ResearchValueBlock text={oldText} expanded={expanded} />
      ) : (
        <div className="grid gap-2 sm:grid-cols-2">
          <ResearchValueBlock label={zh ? "对照" : "Baseline"} text={oldText} muted expanded={expanded} />
          <ResearchValueBlock label={zh ? "本期" : "Current"} text={newText} expanded={expanded} />
        </div>
      )}
    </div>
  );
}

function ResearchValueBlock({
  label,
  text,
  muted = false,
  expanded = false,
}: {
  label?: string;
  text: string;
  muted?: boolean;
  expanded?: boolean;
}) {
  const lines = researchValueLines(text);
  const heightClass = expanded ? "max-h-64" : "max-h-36";
  const textClass = muted ? "text-muted-foreground text-xs" : "text-foreground text-sm font-medium";
  return (
    <div
      className={`min-w-0 rounded-md p-2 ${muted ? "bg-background/50 dark:bg-background/20" : "bg-background/85 shadow-2xs dark:bg-background/40"}`}
    >
      {label && <p className="mb-1 text-muted-foreground text-xs">{label}</p>}
      {lines.length > 1 ? (
        <ul className={`${heightClass} list-disc space-y-1 overflow-auto pl-5 ${textClass}`}>
          {lines.map((line) => (
            <li className="wrap-anywhere" key={line}>
              {line}
            </li>
          ))}
        </ul>
      ) : (
        <p className={`wrap-anywhere ${heightClass} overflow-auto whitespace-pre-wrap ${textClass}`}>{text}</p>
      )}
    </div>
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
  const idParts: string[] = [];
  if (item.product_name && item.product_name !== item.product_id) {
    idParts.push(`${t("对象 ID", "Subject ID")}: ${item.product_id}`);
  }
  if (item.metric_id && item.metric_name && item.metric_name !== item.metric_id) {
    idParts.push(`${t("指标 ID", "Metric ID")}: ${item.metric_id}`);
  }
  const hasCollectedAt = Boolean(item.old_collected_at || item.new_collected_at);
  const hasSources = Boolean(item.old_source || item.new_source);
  const hasMeta =
    hasCollectedAt ||
    Boolean(item.new_status) ||
    Boolean(item.reason) ||
    hasSources ||
    Boolean(item.old_receipts?.length) ||
    Boolean(item.new_receipts?.length);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl" dismissOnOutsideClick>
        <DialogHeader>
          <div className="flex flex-wrap items-center gap-2 pr-8">
            <DialogTitle className="min-w-0 leading-snug">
              <ResearchDiffTitle item={item} />
            </DialogTitle>
            <Badge variant="outline" className={DIFF_TONE_BADGE[tone]}>
              {changeLabel(item.kind, zh)}
            </Badge>
          </div>
          {idParts.length > 0 && <DialogDescription className="text-xs">{idParts.join(" · ")}</DialogDescription>}
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-1.5">
            <h3 className="font-medium text-muted-foreground text-xs">{t("数值对比", "Value comparison")}</h3>
            <ResearchDiffValues
              oldValue={item.old_value}
              newValue={item.new_value}
              absolute={item.absolute}
              percent={item.percent}
              tone={tone}
              expanded
              zh={zh}
            />
          </div>
          {!!item.caliber_changes?.length && <ResearchCaliberChanges changes={item.caliber_changes} zh={zh} />}
          {hasMeta && (
            <div className="space-y-2 border-border/60 border-t pt-3">
              <h3 className="font-medium text-muted-foreground text-xs">
                {t("核验与来源详情", "Verification and source details")}
              </h3>
              <dl className="grid gap-3 text-xs sm:grid-cols-2">
                {hasCollectedAt && (
                  <div className="space-y-0.5">
                    <dt className="text-muted-foreground">{t("采集时间", "Collected at")}</dt>
                    <dd className="wrap-anywhere text-foreground">
                      {item.old_collected_at ?? "—"} → {item.new_collected_at ?? "—"}
                    </dd>
                  </div>
                )}
                {item.new_status && (
                  <div className="space-y-0.5">
                    <dt className="text-muted-foreground">{t("本期状态", "Current status")}</dt>
                    <dd className="wrap-anywhere text-foreground">{changeLabel(item.new_status, zh)}</dd>
                  </div>
                )}
                {item.reason && (
                  <div className="space-y-0.5 sm:col-span-2">
                    <dt className="text-muted-foreground">{t("变化说明", "Reason")}</dt>
                    <dd className="wrap-anywhere whitespace-pre-wrap text-foreground">{item.reason}</dd>
                  </div>
                )}
                {hasSources && (
                  <div className="space-y-0.5 sm:col-span-2">
                    <dt className="text-muted-foreground">{t("数据来源", "Source")}</dt>
                    <dd className="wrap-anywhere text-foreground">
                      {item.old_source ?? "—"} → {item.new_source ?? "—"}
                    </dd>
                  </div>
                )}
                {!!item.old_receipts?.length && (
                  <div className="space-y-0.5">
                    <dt className="text-muted-foreground">{t("上期回执", "Previous receipts")}</dt>
                    <dd className="wrap-anywhere text-foreground tabular-nums">
                      {formatResearchReceipts(item.old_receipts)}
                    </dd>
                  </div>
                )}
                {!!item.new_receipts?.length && (
                  <div className="space-y-0.5">
                    <dt className="text-muted-foreground">{t("本期回执", "Current receipts")}</dt>
                    <dd className="wrap-anywhere text-foreground tabular-nums">
                      {formatResearchReceipts(item.new_receipts)}
                    </dd>
                  </div>
                )}
              </dl>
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
                  "将永久删除该连续研究的期次、成果版本、对比记录和周期计划。已创建的任务会保留在任务列表中。此操作无法撤销。",
                  "This permanently deletes the series, its periods, result versions, baseline history and schedule. Created tasks stay in the task list. This cannot be undone.",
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

function FirstPeriodStatus({
  project,
  first,
  result,
  review,
}: {
  project: string;
  first: Period;
  result?: Version;
  review: () => void;
}) {
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const state = first.task_status ?? "";
  const blocked = result?.baseline_blockers ?? [];
  const ready = state === "achieved" && (result?.status === "validated" || result?.status === "accepted");
  const restart = ["cancelled", "failed", "achieved"].includes(state);
  const action = ready
    ? result?.status === "accepted"
      ? t("核对后将本期设为对比基准。", "Review and set the baseline.")
      : t("先验收本期成果，再将本期设为对比基准。", "Accept this result, then set it as the baseline.")
    : state === "paused"
      ? t("请先恢复任务。", "Resume the task first.")
      : restart
        ? t("请打开任务，检查执行记录后重启并补齐成果。", "Check the task history and restart to complete the result.")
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
              `有 ${blocked.length} 项校验问题。请让 Agent 对照本期研究范围和回执修正后重新提交。`,
              `${blocked.length} validation issues. Ask the agent to correct the submission using this period’s scope and receipts.`,
            )}
          </p>
          <ul className="list-disc pl-5">
            {blocked.slice(0, 3).map((i) => (
              <li className="wrap-anywhere" key={`${i.path}-${i.code}-${i.message}`}>
                {issueLabel(i, zh)}
              </li>
            ))}
          </ul>
          <details>
            <summary className="cursor-pointer">{t("查看全部校验详情", "All validation details")}</summary>
            <ul className="list-disc pl-5">
              {blocked.map((i) => (
                <li className="wrap-anywhere" key={`${i.path}-${i.code}-${i.message}`}>
                  {issueLabel(i, zh)}
                  {zh && !issueLabel(i, zh).includes(i.message) ? ` · ${i.message}` : ""}
                </li>
              ))}
            </ul>
          </details>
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
      </div>
    </section>
  );
}
