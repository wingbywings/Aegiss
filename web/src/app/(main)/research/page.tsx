"use client";

import { Suspense, useCallback, useEffect, useMemo, useState } from "react";

import Link from "next/link";
import { useSearchParams } from "next/navigation";

import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import { filterResearchDiffItems, type ResearchDiffItem, researchStatusLabel } from "@/lib/research-diff";
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

import { ResearchAutomation } from "./automation";

type Series = { id: number; title: string; baseline_version_id?: number };
type Period = {
  id: number;
  period_no: number;
  exploration_id?: number;
  source_version_id?: number;
  previous_baseline_version_id?: number;
  status: string;
};
type Version = {
  id: number;
  period_id: number;
  status: string;
  exploration_id?: number;
  baseline_blockers?: { message: string }[];
};
type Diff = {
  summary: Record<string, number>;
  items: ResearchDiffItem[];
  checks?: { source_id: string; checked_at: string; status: string; receipt_id?: number; reason?: string }[];
};

function parsePairs(raw: string) {
  return raw
    .split(/[\n,]/)
    .map((part) => part.trim())
    .filter(Boolean)
    .map((part) => {
      const [id, ...rest] = part.split(":");
      return { id: id.trim(), name: rest.join(":").trim() || id.trim() };
    });
}

function ResearchPageInner() {
  const { projectId } = useConsoleContext();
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
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [title, setTitle] = useState("");
  const [products, setProducts] = useState("p1:Product 1, p2:Product 2, p3:Product 3, p4:Product 4, p5:Product 5");
  const [metrics, setMetrics] = useState("price:Price, feature:Feature");
  const [sources, setSources] = useState(
    "src-p1:https://example.org/p1, src-p2:https://example.org/p2, src-p3:https://example.org/p3, src-p4:https://example.org/p4, src-p5:https://example.org/p5",
  );
  const seriesId = Number(params.get("series") || current?.id || 0);

  const load = useCallback(async () => {
    if (!projectId) return;
    const list = await runtimeFetch<{ items: Series[] }>(`/api/v1/projects/${projectId}/research`);
    setSeries(list.items);
    const selected = list.items.find((item) => item.id === seriesId) ?? list.items[0];
    setCurrent(selected);
    if (selected) {
      const detail = await runtimeFetch<{ series: Series; periods: Period[]; versions: Version[] }>(
        `/api/v1/projects/${projectId}/research/${selected.id}`,
      );
      setPeriods(detail.periods);
      setVersions(detail.versions ?? []);
    } else {
      setPeriods([]);
      setVersions([]);
    }
  }, [projectId, seriesId]);

  useEffect(() => {
    load().catch((err: unknown) => setError(err instanceof Error ? err.message : "error"));
  }, [load]);

  useEffect(() => {
    const start = params.get("from") ?? "";
    const end = params.get("to") ?? "";
    setFrom(start);
    setTo(end);
    setDiff(undefined);
    if (!projectId || !/^\d+$/.test(start) || !/^\d+$/.test(end)) return;
    const controller = new AbortController();
    void runtimeFetch<Diff>(`/api/v1/projects/${projectId}/research/diff?from=${start}&to=${end}`, {
      signal: controller.signal,
    })
      .then(setDiff)
      .catch((err: unknown) => {
        if (!controller.signal.aborted) setError(err instanceof Error ? err.message : "error");
      });
    return () => controller.abort();
  }, [params, projectId]);

  const items = useMemo(() => filterResearchDiffItems(diff?.items ?? [], filter, kind), [diff, filter, kind]);
  const selectedVersion = versions.find((item) => String(item.id) === to);

  if (!projectId) return <EmptyDomain />;

  async function createSeries() {
    setBusy(true);
    setError("");
    try {
      const created = await runtimeMutate<{ series: Series; task: { id: number } }>(
        `/api/v1/projects/${projectId}/research`,
        {
          title,
          scope: {
            products: parsePairs(products),
            metrics: parsePairs(metrics),
            sources: parsePairs(sources).map((item) => ({ id: item.id, url: item.name, required: true })),
          },
        },
      );
      window.location.href = `/tasks/?project=${projectId}&id=${created.task.id}`;
    } catch (err) {
      setError(err instanceof RuntimeAPIError ? err.message : t("无法创建连续研究", "Could not create research"));
    } finally {
      setBusy(false);
    }
  }

  async function compare() {
    setError("");
    try {
      setDiff(await runtimeFetch<Diff>(`/api/v1/projects/${projectId}/research/diff?from=${from}&to=${to}`));
    } catch (err) {
      setError(
        err instanceof RuntimeAPIError ? err.message : t("无法比较这两个版本", "Could not compare these versions"),
      );
    }
  }

  async function accept() {
    if (!to) return;
    setBusy(true);
    setError("");
    try {
      await runtimeMutate(`/api/v1/projects/${projectId}/research/versions/${to}/accept`, {});
      await load();
    } catch (err) {
      setError(err instanceof RuntimeAPIError ? err.message : t("验收失败", "Acceptance failed"));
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
    } catch (err) {
      setError(err instanceof RuntimeAPIError ? err.message : t("确认失败", "Confirmation failed"));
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
      <h1 className="font-semibold text-xl">{t("连续研究", "Continuous research")}</h1>
      {error && (
        <p className="text-destructive" role="alert">
          {error}
        </p>
      )}
      <section className="space-y-2 rounded-lg border p-4 text-sm">
        <strong>{t("开始第一期", "Start the first period")}</strong>
        <Input value={title} onChange={(e) => setTitle(e.target.value)} placeholder={t("研究标题", "Research title")} />
        <Input
          value={products}
          onChange={(e) => setProducts(e.target.value)}
          placeholder={t("产品 ID:名称，逗号分隔", "Product id:name, comma separated")}
        />
        <Input
          value={metrics}
          onChange={(e) => setMetrics(e.target.value)}
          placeholder={t("指标 ID:名称，逗号分隔", "Metric id:name, comma separated")}
        />
        <Input
          value={sources}
          onChange={(e) => setSources(e.target.value)}
          placeholder={t("来源 ID:URL，逗号分隔", "Source id:URL, comma separated")}
        />
        <Button disabled={busy || !title.trim()} onClick={createSeries}>
          {t("创建第一期任务", "Create first period")}
        </Button>
      </section>
      {!series.length && <p className="text-muted-foreground">{t("暂无连续研究", "No research series yet")}</p>}
      <div className="flex flex-wrap gap-2">
        {series.map((item) => (
          <Link key={item.id} href={`/research/?series=${item.id}`} className="rounded border px-3 py-1 text-sm">
            {item.title}
            {item.baseline_version_id ? ` · V${item.baseline_version_id}` : ""}
          </Link>
        ))}
      </div>
      {current && (
        <p className="text-sm">
          {t("当前正式基线", "Official baseline")} #{current.baseline_version_id ?? "—"}
        </p>
      )}
      <ResearchAutomation
        key={projectId + "-" + current?.id}
        project={projectId}
        series={current?.id}
        baseline={current?.baseline_version_id}
      />
      {!!periods.length && (
        <ol className="space-y-2 text-sm">
          {periods.map((period) => {
            const periodVersions = versions.filter((item) => item.period_id === period.id);
            return (
              <li key={period.id} className="rounded border p-3">
                {t("第", "Period")} {period.period_no}
                {period.exploration_id ? (
                  <>
                    {" · "}
                    <Link className="underline" href={`/tasks/?project=${projectId}&id=${period.exploration_id}`}>
                      {t("任务", "Task")} #{period.exploration_id}
                    </Link>
                  </>
                ) : null}
                {period.source_version_id ? ` · ${t("来源版本", "Source")} #${period.source_version_id}` : ""}
                {periodVersions.map((version) => (
                  <p key={version.id}>
                    {t("成果版本", "Result")} #{version.id} ·{" "}
                    {version.id === current?.baseline_version_id
                      ? t("正式基线", "Official baseline")
                      : version.status === "confirmed"
                        ? t("已确认", "Confirmed")
                        : researchStatusLabel(version.status, zh)}
                    {!!version.baseline_blockers?.length &&
                      ` · ${t("阻塞", "Blocked")}: ${version.baseline_blockers.map((item) => item.message).join("; ")}`}
                  </p>
                ))}
              </li>
            );
          })}
        </ol>
      )}
      <div className="grid gap-2 md:grid-cols-4">
        <Input
          value={from}
          onChange={(e) => setFrom(e.target.value)}
          placeholder={t("起始版本 ID", "From version ID")}
        />
        <Input value={to} onChange={(e) => setTo(e.target.value)} placeholder={t("目标版本 ID", "To version ID")} />
        <Button onClick={compare}>{t("比较版本", "Compare versions")}</Button>
        <Button variant="outline" disabled={busy} onClick={accept}>
          {t("验收本期成果", "Accept this version")}
        </Button>
      </div>
      <div className="flex flex-wrap gap-2">
        <Button variant="outline" disabled={busy} onClick={confirm}>
          {t("确认正式基线", "Confirm baseline")}
        </Button>
        <Button variant="outline" disabled={busy} onClick={() => reject(true)}>
          {t("要求返工", "Request rework")}
        </Button>
        <Button variant="ghost" disabled={busy} onClick={() => reject(false)}>
          {t("拒绝并保留原基线", "Reject and keep baseline")}
        </Button>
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
      {selectedVersion && (
        <p className="text-sm">
          {t("目标版本状态", "Selected version")} #{selectedVersion.id} ·{" "}
          {researchStatusLabel(selectedVersion.status, zh)}
        </p>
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
              onChange={(e) => setFilter(e.target.value)}
              placeholder={t("按产品或指标筛选", "Filter product or metric")}
            />
            <Input value={kind} onChange={(e) => setKind(e.target.value)} placeholder={t("变化类型", "Change kind")} />
          </div>
          {!items.length && <p>{t("没有匹配的差异项", "No matching differences")}</p>}
          {items.map((item) => (
            <article key={`${item.product_id}-${item.metric_id}-${item.kind}`} className="rounded border p-3 text-sm">
              <div className="flex flex-wrap gap-2">
                <strong>
                  {item.product_id}
                  {item.metric_id ? ` / ${item.metric_id}` : ""}
                </strong>
                <Badge variant="outline">{item.kind}</Badge>
              </div>
              <p>
                {String(item.old_value ?? "—")} → {String(item.new_value ?? "—")}
                {item.absolute ? ` · Δ ${item.absolute}` : ""}
                {item.percent ? ` (${item.percent}%)` : ""}
              </p>
              <p className="text-muted-foreground">
                {item.old_collected_at} → {item.new_collected_at} · {item.new_status} · {item.reason}
              </p>
              <p className="text-muted-foreground">
                {t("来源", "Source")} {item.old_source || "—"} → {item.new_source || "—"}
                {item.old_receipts?.length
                  ? ` · ${t("上期回执", "Previous receipts")} ${item.old_receipts.join(",")}`
                  : ""}
                {item.new_receipts?.length
                  ? ` · ${t("本期回执", "Current receipts")} ${item.new_receipts.join(",")}`
                  : ""}
              </p>
            </article>
          ))}
        </section>
      )}
    </div>
  );
}

export default function ResearchPage() {
  return (
    <Suspense>
      <ResearchPageInner />
    </Suspense>
  );
}
