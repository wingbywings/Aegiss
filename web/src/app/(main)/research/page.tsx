"use client";

import { Suspense, useCallback, useEffect, useMemo, useState } from "react";

import Link from "next/link";
import { useSearchParams } from "next/navigation";

import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import { ResearchContinue } from "@/components/console/research-continue";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import type { Interval, Week } from "@/lib/research-brief";
import {
  changeLabel,
  filterResearchDiffItems,
  formatResearchReceipts,
  formatResearchValue,
  isLongResearchValue,
  issueLabel,
  paginateResearchDiffItems,
  type ResearchDiffItem,
  type ResearchIssue,
  researchStatusLabel,
  researchValueLines,
} from "@/lib/research-diff";
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

import { ResearchAutomation } from "./automation";
import { ResearchCreator } from "./create";

type Series = { id: number; title: string; baseline_version_id?: number };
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
  if (!projectId) return <EmptyDomain />;
  return <ResearchPageInner key={projectId + "-" + params.toString()} projectId={projectId} />;
}

function ResearchPageInner({ projectId }: { projectId: string }) {
  const params = useSearchParams();
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const [series, setSeries] = useState<Series[]>([]);
  const [current, setCurrent] = useState<Series>();
  const [periods, setPeriods] = useState<Period[]>([]);
  const [versions, setVersions] = useState<Version[]>([]);
  const [from, setFrom] = useState(params.get("from") ?? "");
  const [to, setTo] = useState(params.get("to") ?? "");
  const [diff, setDiff] = useState<Diff>();
  const [filter, setFilter] = useState("");
  const [kind, setKind] = useState("");
  const [page, setPage] = useState(0);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const seriesId = params.has("project") && params.get("project") !== projectId ? 0 : Number(params.get("series") || 0);
  const [creating, setCreating] = useState(false);

  const load = useCallback(async () => {
    const list = await runtimeFetch<{ items: Series[] }>(`/api/v1/projects/${projectId}/research`);
    const selected = seriesId > 0 ? { id: seriesId } : list.items[0];
    const detail = selected
      ? await runtimeFetch<{ series: Series; periods: Period[]; versions: Version[] }>(
          `/api/v1/projects/${projectId}/research/${selected.id}`,
        )
      : undefined;
    setSeries(
      detail && !list.items.some((v) => v.id === detail.series.id) ? [detail.series, ...list.items] : list.items,
    );
    setCurrent(detail?.series);
    setPeriods(detail?.periods ?? []);
    const results = detail?.versions ?? [];
    setVersions(results);
    const baseline = detail?.series.baseline_version_id;
    const latest = results.at(-1);
    const prior = baseline === latest?.id ? results.at(-2)?.id : (baseline ?? results.at(-2)?.id);
    setTo((prev) => (results.some((v) => String(v.id) === prev) ? prev : String(latest?.id ?? "")));
    setFrom((prev) => (results.some((v) => String(v.id) === prev) ? prev : String(prior ?? "")));
    setLoaded(true);
  }, [projectId, seriesId]);
  useEffect(() => {
    void load().catch((e: unknown) => setError(e instanceof Error ? e.message : "error"));
  }, [load]);
  useEffect(() => {
    setDiff(undefined);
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
  const first = periods[0];
  const firstResult = versions.findLast((v) => v.period_id === first?.id && v.revision === first.task_revision);
  const selectedVersion = versions.find((v) => String(v.id) === to);
  const selectedPeriod = periods.find((p) => p.id === selectedVersion?.period_id);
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
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="font-semibold text-xl">{t("连续研究", "Continuous research")}</h1>
        {series.length > 0 && (
          <Button variant="outline" onClick={() => setCreating(!creating)}>
            {creating ? t("收起创建表单", "Hide form") : t("新建连续研究", "New research series")}
          </Button>
        )}
      </div>
      {error && (
        <p className="text-destructive" role="alert">
          {error}
        </p>
      )}
      {!loaded && !error && <p role="status">{t("读取研究中…", "Loading research…")}</p>}
      {loaded && (
        <div hidden={series.length > 0 && !creating}>
          <ResearchCreator project={projectId} />
        </div>
      )}
      {loaded && current && (
        <>
          <div className="flex flex-wrap gap-2">
            {series.map((item) => (
              <Link
                key={item.id}
                href={`/research/?project=${projectId}&series=${item.id}`}
                aria-current={current.id === item.id ? "page" : undefined}
                className="rounded-lg border px-3 py-2 text-sm aria-current:bg-primary aria-current:text-primary-foreground"
              >
                {item.title}
                {item.baseline_version_id ? ` · V${item.baseline_version_id}` : ""}
              </Link>
            ))}
          </div>
          {current.baseline_version_id ? (
            <p className="text-muted-foreground text-sm">
              {t(
                `当前对比基准为 V${current.baseline_version_id}，可从该版本继续或设置周期计划。`,
                `V${current.baseline_version_id} is your baseline. Continue from it or set up recurring runs.`,
              )}
            </p>
          ) : (
            first && (
              <FirstPeriodStatus
                project={projectId}
                first={first}
                result={firstResult}
                review={() => {
                  if (firstResult) setTo(String(firstResult.id));
                  document.getElementById("research-results")?.scrollIntoView({ block: "start" });
                }}
              />
            )
          )}
          <ResearchAutomation
            key={projectId + "-" + current.id + "-" + (current.baseline_version_id ?? 0)}
            project={projectId}
            series={current.id}
            baseline={current.baseline_version_id}
            suggested={periods[0]?.frozen_input?.interval ?? periods[0]?.frozen_input?.weekly}
            confirmed={versions.filter((v) => v.status === "confirmed").map((v) => ({ id: v.id, label: label(v) }))}
          />
          {!!periods.length && (
            <details open={periods.length < 4} className="space-y-3">
              <summary className="cursor-pointer text-sm font-medium">
                {t("研究历史", "Research history")} · {periods.length}
              </summary>
              <ol className="space-y-2 text-sm">
                {periods
                  .slice()
                  .reverse()
                  .map((period) => {
                    const periodVersions = versions.filter((item) => item.period_id === period.id);
                    return (
                      <li key={period.id} className="rounded border p-3">
                        {t("第", "Period")} {period.period_no}
                        {period.exploration_id ? (
                          <>
                            {" · "}
                            <Link
                              className="underline"
                              href={`/tasks/?project=${projectId}&id=${period.exploration_id}`}
                            >
                              {t("任务", "Task")} #{period.exploration_id}
                            </Link>
                          </>
                        ) : null}
                        {period.source_version_id ? ` · ${t("来源版本", "Source")} #${period.source_version_id}` : ""}
                        {periodVersions.map((version) => (
                          <p key={version.id}>
                            {t("成果版本", "Result")}{" "}
                            <button
                              className="cursor-pointer underline"
                              type="button"
                              disabled={busy}
                              onClick={() => {
                                setTo(String(version.id));
                                setFrom(String(period.previous_baseline_version_id ?? ""));
                                document.getElementById("research-results")?.scrollIntoView({ block: "start" });
                              }}
                            >
                              V{version.id}
                            </button>{" "}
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
                        ))}
                      </li>
                    );
                  })}
              </ol>
            </details>
          )}
          {versions.length > 0 && (
            <section id="research-results" className="space-y-3 rounded-xl border p-4 text-sm">
              <h2 className="font-semibold">{t("查看成果与对比变化", "Review and compare results")}</h2>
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
                <details key={to}>
                  <summary className="cursor-pointer font-medium">{t("阅读本期报告", "Read report")}</summary>
                  <pre className="mt-2 max-h-96 overflow-auto whitespace-pre-wrap break-words rounded bg-muted p-3 text-sm">
                    {selectedVersion.report}
                  </pre>
                </details>
              )}
              {canReject && !readyForReview && (
                <p className="text-sm text-muted-foreground">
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
              {selectedVersion?.id === current.baseline_version_id && selectedVersion && (
                <ResearchContinue project={projectId} key={selectedVersion.id} versionId={selectedVersion.id} />
              )}
              <div className="flex flex-wrap items-center gap-3">
                {to && (
                  <>
                    <a className="underline" href={`/api/v1/projects/${projectId}/research/versions/${to}/report`}>
                      {t("下载 Markdown", "Download Markdown")}
                    </a>
                    <a className="underline" href={`/api/v1/projects/${projectId}/research/versions/${to}/data`}>
                      {t("下载 JSON", "Download JSON")}
                    </a>
                  </>
                )}
                {from && (
                  <a className="underline" href={`/api/v1/projects/${projectId}/research/versions/${from}/data`}>
                    {t("下载对照期 JSON", "Download baseline JSON")}
                  </a>
                )}
              </div>
            </section>
          )}
          {diff && (
            <section className="space-y-3">
              <p className="text-sm">
                {t("已核实无变化", "Verified unchanged")} {diff.summary.unchanged ?? 0} · {t("未核实", "Unverified")}{" "}
                {diff.summary.unverified ?? 0} · {t("变化", "Changed")} {diff.summary.changed ?? 0}
              </p>
              {!!diff.checks?.length && (
                <ul className="list-disc pl-5 text-sm">
                  {diff.checks.map((check) => (
                    <li key={`${check.source_id}-${check.checked_at}`}>
                      {check.source_id} · {check.checked_at} · {check.status}
                      {check.receipt_id ? ` · ${t("回执", "Receipt")} #${check.receipt_id}` : ""}
                      {check.reason ? ` · ${check.reason}` : ""}
                    </li>
                  ))}
                </ul>
              )}
              <div className="flex gap-2">
                <Input
                  value={filter}
                  onChange={(e) => {
                    setFilter(e.target.value);
                    setPage(0);
                  }}
                  placeholder={t("按研究对象或关注内容筛选", "Filter by subject or measure")}
                />
                <select
                  aria-label={t("变化类型", "Change kind")}
                  className={selector}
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
                <p className="text-muted-foreground text-sm">
                  {t(`共 ${items.length} 项`, `${items.length} items`)}
                  {paged.pages > 1 ? ` · ${paged.page + 1} / ${paged.pages}` : ""}
                </p>
              )}
              {paged.items.map((item) => (
                <ResearchDiffCard key={`${item.product_id}-${item.metric_id}-${item.kind}`} item={item} zh={zh} />
              ))}
              {paged.pages > 1 && (
                <div className="flex flex-wrap items-center gap-2">
                  <span className="mr-auto text-sm">
                    {paged.page + 1} / {paged.pages}
                  </span>
                  <Button variant="outline" disabled={paged.page <= 0} onClick={() => setPage(paged.page - 1)}>
                    {t("上一页", "Previous")}
                  </Button>
                  <Button
                    variant="outline"
                    disabled={paged.page + 1 >= paged.pages}
                    onClick={() => setPage(paged.page + 1)}
                  >
                    {t("下一页", "Next")}
                  </Button>
                </div>
              )}
            </section>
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

function ResearchDiffCard({ item, zh }: { item: ResearchDiffItem; zh: boolean }) {
  const t = (a: string, b: string) => (zh ? a : b);
  return (
    <article className="min-w-0 space-y-2 rounded border p-3 text-sm">
      <div className="flex flex-wrap gap-2">
        <strong className="wrap-anywhere min-w-0">
          {item.product_name ?? item.product_id}
          {item.metric_id ? ` / ${item.metric_name ?? item.metric_id}` : ""}
        </strong>
        <Badge variant="outline">{changeLabel(item.kind, zh)}</Badge>
      </div>
      <ResearchDiffValues
        oldValue={item.old_value}
        newValue={item.new_value}
        absolute={item.absolute}
        percent={item.percent}
        zh={zh}
      />
      <p className="wrap-anywhere text-muted-foreground">
        {item.old_collected_at} → {item.new_collected_at} · {item.new_status} · {item.reason}
      </p>
      <p className="wrap-anywhere text-muted-foreground">
        {t("来源", "Source")} {item.old_source ?? "—"} → {item.new_source ?? "—"}
        {item.old_receipts?.length
          ? ` · ${t("上期回执", "Previous receipts")} ${formatResearchReceipts(item.old_receipts)}`
          : ""}
        {item.new_receipts?.length
          ? ` · ${t("本期回执", "Current receipts")} ${formatResearchReceipts(item.new_receipts)}`
          : ""}
      </p>
    </article>
  );
}

function ResearchDiffValues({
  oldValue,
  newValue,
  absolute,
  percent,
  zh,
}: {
  oldValue: unknown;
  newValue: unknown;
  absolute?: string;
  percent?: string;
  zh: boolean;
}) {
  const oldText = formatResearchValue(oldValue);
  const newText = formatResearchValue(newValue);
  const same = oldText === newText;
  const long = isLongResearchValue(oldText) || isLongResearchValue(newText);
  const delta = (
    <>
      {absolute ? ` · Δ ${absolute}` : ""}
      {percent ? ` (${percent}%)` : ""}
    </>
  );
  if (!long) {
    return (
      <p className="wrap-anywhere">
        {same ? oldText : `${oldText} → ${newText}`}
        {delta}
      </p>
    );
  }
  return (
    <div className="space-y-2">
      {same ? (
        <ResearchValueBlock text={oldText} />
      ) : (
        <>
          <ResearchValueBlock label={zh ? "对照" : "Baseline"} text={oldText} />
          <ResearchValueBlock label={zh ? "本期" : "Current"} text={newText} />
        </>
      )}
      {(absolute ?? percent) && <p className="text-muted-foreground">{delta}</p>}
    </div>
  );
}

function ResearchValueBlock({ label, text }: { label?: string; text: string }) {
  const lines = researchValueLines(text);
  return (
    <div className="min-w-0 rounded bg-muted/40 p-2">
      {label && <p className="mb-1 text-muted-foreground text-xs">{label}</p>}
      {lines.length > 1 ? (
        <ol className="max-h-64 list-decimal space-y-1 overflow-auto pl-5">
          {lines.map((line) => (
            <li className="wrap-anywhere" key={line}>
              {line}
            </li>
          ))}
        </ol>
      ) : (
        <p className="wrap-anywhere max-h-64 overflow-auto whitespace-pre-wrap">{text}</p>
      )}
    </div>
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
  const labels: Record<string, string> = {
    open: t("执行中", "Running"),
    paused: t("已暂停", "Paused"),
    cancelled: t("已取消", "Cancelled"),
    failed: t("失败", "Failed"),
    achieved: t("已达成", "Completed"),
  };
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
    <section className="space-y-2 rounded-lg border bg-muted/30 p-4 text-sm">
      <h2 className="font-medium">
        {t("第一期", "First period")} · {t("任务", "Task")} #{first.exploration_id} · {labels[state] ?? state} ·{" "}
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
              <li className="wrap-anywhere" key={i.path + "-" + i.code + "-" + i.message}>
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
                  {zh && !issueLabel(i, zh).includes(i.message) ? " · " + i.message : ""}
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
