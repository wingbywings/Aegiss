"use client";

import { useEffect, useState } from "react";

import { useLocale } from "@/lib/locale";
import { issueLabel, type ResearchIssue, researchStatusLabel } from "@/lib/research-diff";
import { runtimeFetch } from "@/lib/runtime-api";

type Preview = {
  scope?: { products?: { id: string; name: string }[]; metrics?: { id: string; name: string }[] };
};

export function ResearchTaskPanel({ project, task }: { project: string; task: number }) {
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const [data, setData] = useState<{
    series?: { id: number; title: string; baseline_version_id?: number };
    period?: { id: number; period_no: number; source_version_id?: number; frozen_input?: Preview };
    version?: Version;
  }>();
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    setData(undefined);
    setError("");
    void runtimeFetch<typeof data>(`/api/v1/explorations/${task}/research`, { signal: controller.signal })
      .then(setData)
      .catch(() => {
        if (!controller.signal.aborted) setError(zh ? "无法读取连续研究状态" : "Could not load research status");
      });
    return () => controller.abort();
  }, [task, zh]);
  if (!data?.period) return null;
  const version = data.version;
  const scope = data.period.frozen_input?.scope;
  return (
    <section className="space-y-2 rounded-xl border border-violet-200/80 bg-violet-50/80 p-4 text-sm shadow-xs sm:p-5 dark:border-violet-400/25 dark:bg-violet-500/10">
      <h2 className="font-semibold">
        {t("连续研究", "Continuous research")} · {data.series?.title} · {t("第", "Period")} {data.period.period_no}
      </h2>
      <p>
        {t("来源版本", "Source version")} #{data.period.source_version_id ?? "—"} · {t("当前对比基准", "Baseline")} #
        {data.series?.baseline_version_id ?? "—"}
      </p>
      {scope && (
        <details>
          <summary className="cursor-pointer">{t("本期研究范围", "Scope for this period")}</summary>
          <p className="break-words">
            {t("研究对象", "Subjects")} · {scope.products?.map((v) => v.name).join("、")}
          </p>
          <p className="break-words">
            {t("关注内容", "Measures")} · {scope.metrics?.map((v) => v.name).join("、")}
          </p>
        </details>
      )}
      {!version && (
        <a className="underline" href={`/research/?project=${project}&series=${data.series?.id}`}>
          {t("查看研究进度或修改周期", "View progress or change schedule")}
        </a>
      )}
      {version && (
        <>
          <p>
            {t("本期成果", "This period")} #{version.id} · {researchStatusLabel(version.status, zh)}
          </p>
          {!!version.baseline_blockers?.length && (
            <ul className="list-disc pl-5 text-destructive">
              {version.baseline_blockers.map((item) => (
                <li key={`${item.path}-${item.code}-${item.message}`}>{issueLabel(item, zh)}</li>
              ))}
            </ul>
          )}
          <a
            className="underline"
            href={`/research/?project=${project}&series=${data.series?.id}&to=${version.id}&from=${data.series?.baseline_version_id ?? ""}`}
          >
            {t("查看成果、对比基准与周期计划", "View results, baseline and schedule")}
          </a>
        </>
      )}
      {error && <p role="alert">{error}</p>}
    </section>
  );
}

type Version = { id: number; status: string; baseline_blockers?: ResearchIssue[] };

export async function loadResearchVersion(project: string, id: number) {
  return runtimeFetch<Version>(`/api/v1/projects/${project}/research/versions/${id}`);
}
