"use client";
import { useEffect, useState } from "react";

import { ChartColumn, RefreshCw } from "lucide-react";

import { ModuleBlock, ModuleCard } from "@/components/console/detail-layout";
import { Button } from "@/components/ui/button";
import { useLocale } from "@/lib/locale";
import { type JevInstance, type JudgeUsage, judgeUsage, type LLMProfile } from "@/lib/runtime-api";
import { cn } from "@/lib/utils";

import { selectClass } from "../settings/credential-panel";

export function JudgeStats({
  initial,
  instances,
  models,
}: {
  initial: JudgeUsage;
  instances: JevInstance[];
  models: LLMProfile[];
}) {
  const zh = useLocale().locale === "zh";
  const t = (cn: string, en: string) => (zh ? cn : en);
  const [reviewer, setReviewer] = useState("");
  const [days, setDays] = useState(30);
  const [revision, refresh] = useState(0);
  const [stats, setStats] = useState(initial);
  const [options, setOptions] = useState(initial.reviewers);
  const [error, setError] = useState(false);
  const [focus, setFocus] = useState("");
  // biome-ignore lint/correctness/useExhaustiveDependencies: refresh on demand and after saving
  useEffect(() => {
    const ac = new AbortController();
    setError(false);
    setFocus("");
    void judgeUsage(days, reviewer, ac.signal)
      .then((v) => {
        if (ac.signal.aborted) return;
        setStats(v);
        if (!reviewer) setOptions(v.reviewers);
      })
      .catch(() => {
        if (!ac.signal.aborted) setError(true);
      });
    return () => ac.abort();
  }, [days, reviewer, revision, initial]);
  function label(key: string) {
    if (key === "pool") return t("默认模型池", "Model pool");
    if (key === "legacy") return t("旧记录", "Legacy");
    if (key === "jev:environment") return "Jev · ENV";
    if (key.startsWith("jev:")) return `Jev · ${instances.find((i) => i.id === key.slice(4))?.name ?? key.slice(4)}`;
    return models.find((i) => `profile:${i.id}` === key)?.name ?? key;
  }
  const chart = Array.from({ length: days }, (_, i) => {
    const key = new Date(Date.now() - (days - i - 1) * 86400000).toISOString().slice(0, 10);
    const row = stats.daily.find((r) => r.key === key);
    return { key, input: row?.input_tokens ?? 0, output: row?.output_tokens ?? 0, count: row?.attempts ?? 0 };
  });
  const ceiling = Math.max(1, ...chart.map((d) => d.input + d.output));
  const active = chart.find((d) => d.key === focus) ?? chart[days - 1];
  const describe = (d: typeof active) =>
    `${d.key}   ·   ${d.count} ${t("次尝试", "attempts")}   ·   ${t("输入", "In")} ${d.input.toLocaleString()}   ·   ${t("输出", "Out")} ${d.output.toLocaleString()}`;
  const cards = [
    [t("累计审查", "Reviews"), stats.calls.toLocaleString()],
    [t("审查尝试", "Attempts"), stats.attempts.toLocaleString()],
    [
      t("失败率", "Failure rate"),
      stats.measured
        ? `${((100 * stats.failures) / stats.measured).toFixed(1)}% (${stats.failures}/${stats.measured})`
        : "—",
    ],
    [t("平均耗时", "Mean latency"), stats.measured ? `${stats.avg_latency_ms} ms` : "—"],
  ];
  return (
    <ModuleCard
      tone="indigo"
      title={t("审批模型用量", "Reviewer usage")}
      actions={
        <>
          <select
            aria-label={t("按审批实例筛选", "Filter by reviewer")}
            className={`${selectClass} max-w-full sm:w-52`}
            value={reviewer}
            onChange={(e) => setReviewer(e.target.value)}
          >
            <option value="">{t("全部审批模型", "All reviewers")}</option>
            {Array.from(new Set([...options.map((o) => o.key), ...instances.map((i) => `jev:${i.id}`)])).map((key) => (
              <option value={key} key={key}>
                {label(key)}
              </option>
            ))}
          </select>
          <Button size="sm" variant="outline" onClick={() => refresh((v) => v + 1)}>
            <RefreshCw />
            {t("刷新", "Refresh")}
          </Button>
        </>
      }
    >
      {error && (
        <p role="alert" className="text-destructive">
          {t("统计刷新失败，显示上次数据。", "Refresh failed. Showing previous data.")}
        </p>
      )}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        {cards.map(([name, value]) => (
          <ModuleBlock key={name} title={name}>
            <p className="font-semibold text-base tabular-nums">{value}</p>
          </ModuleBlock>
        ))}
      </div>
      <div className="text-muted-foreground text-xs">
        <p>
          {t("本地失败", "Local failures")} {stats.local_failures} · {t("Jev 已发起", "Jev started")} {stats.started} ·{" "}
          {t("收到响应", "Responses")} {stats.responses} ·{" "}
          {t("失败率与平均耗时排除已知本地失败", "Known local failures excluded from failure rate and latency")}
        </p>
        {t("累计输入", "Total input")} {stats.input_tokens.toLocaleString()} · {t("输出", "Output")}{" "}
        {stats.output_tokens.toLocaleString()} · {t("缓存读取 / 写入", "Cache read / write")}{" "}
        {stats.cache_read.toLocaleString()} / {stats.cache_write.toLocaleString()} tokens
      </div>
      <div className="flex flex-wrap items-center gap-2 border-t border-background/70 pt-3 text-xs dark:border-white/10">
        <strong className="mr-auto flex items-center gap-1.5">
          <ChartColumn className="size-4 text-muted-foreground" aria-hidden="true" />
          {t("每日 Token 用量", "Daily tokens")} · UTC
        </strong>
        <span className="rounded bg-sky-600 px-2 py-1 text-white">{t("输入", "In")}</span>
        <span className="rounded bg-teal-700 px-2 py-1 text-white">{t("输出", "Out")}</span>
        <select
          aria-label={t("统计天数", "Trend period")}
          className={cn(selectClass, "h-8 w-auto px-2 text-xs")}
          value={days}
          onChange={(e) => setDays(Number(e.target.value))}
        >
          {[7, 30, 90].map((n) => (
            <option key={n} value={n}>
              {n} {t("天", "days")}
            </option>
          ))}
        </select>
      </div>
      <div className="flex h-28 items-end gap-px border-b border-background/70 bg-muted/25 dark:border-white/10">
        {chart.map((d) => (
          <button
            type="button"
            key={d.key}
            title={describe(d)}
            aria-label={describe(d)}
            onFocus={() => setFocus(d.key)}
            onMouseEnter={() => setFocus(d.key)}
            onClick={() => setFocus(d.key)}
            className="flex h-full min-w-0 flex-1 flex-col justify-end hover:bg-muted focus-visible:outline"
          >
            <span className="bg-teal-700" style={{ height: `${(100 * d.output) / ceiling}%` }} />
            <span className="bg-sky-600" style={{ height: `${(100 * d.input) / ceiling}%` }} />
          </button>
        ))}
      </div>
      <div className="flex justify-between text-muted-foreground text-xs">
        <span>{chart[0].key}</span>
        <span>{chart[days - 1].key}</span>
      </div>
      <p className="text-xs tabular-nums">{describe(active)}</p>
      {stats.measured < stats.attempts && (
        <p className="text-muted-foreground text-xs">
          {t(
            "旧记录仅计入历史用量，失败率和耗时按实测调用计算。",
            "Latency and failures exclude historical aggregates.",
          )}
        </p>
      )}
    </ModuleCard>
  );
}
