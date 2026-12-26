"use client";

import { useEffect, useState } from "react";

import { Zap } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { useLocale } from "@/lib/locale";
import { advancementModeLabel, continuityModeLabel } from "@/lib/research-brief";
import { issueLabel, type ResearchIssue, researchStatusLabel } from "@/lib/research-diff";
import { runtimeFetch } from "@/lib/runtime-api";

type Preview = {
  scope?: {
    objective?: string;
    deliverable_spec?: string;
    continuity_mode?: string;
    advancement_mode?: string;
    turbo_mode?: boolean;
    record_key?: string;
  };
};

type Version = {
  id: number;
  status: string;
  data?: { headline?: string };
  baseline_blockers?: ResearchIssue[];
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
      <h2 className="flex flex-wrap items-center gap-2 font-semibold">
        <span>
          {t("连续研究", "Continuous research")} · {data.series?.title} · {t("第", "Period")} {data.period.period_no}
        </span>
        {scope?.turbo_mode && (
          <Badge
            variant="secondary"
            className="gap-1 bg-amber-100 text-amber-900 dark:bg-amber-950 dark:text-amber-200"
          >
            <Zap className="size-3" />
            Turbo
          </Badge>
        )}
      </h2>
      <p className="text-muted-foreground text-xs">
        {continuityModeLabel(scope?.continuity_mode, zh)} · {advancementModeLabel(scope?.advancement_mode, zh)}
        {data.period.source_version_id ? ` · ${t("参考上期", "Previous")} V${data.period.source_version_id}` : ""}
      </p>
      {scope?.objective && (
        <details>
          <summary className="cursor-pointer">{t("本期研究目标与交付要求", "Objective & deliverables")}</summary>
          <p className="mt-1 whitespace-pre-wrap break-words text-xs">{scope.objective}</p>
          {scope.deliverable_spec && (
            <p className="mt-1 whitespace-pre-wrap break-words text-muted-foreground text-xs">
              {scope.deliverable_spec}
            </p>
          )}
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
            {t("本期成果", "This period")} V{version.id} · {researchStatusLabel(version.status, zh)}
            {version.data?.headline ? ` · ${version.data.headline}` : ""}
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
            {t("查看报告、结构化记录与周期计划", "View report, records and schedule")}
          </a>
        </>
      )}
      {error && <p role="alert">{error}</p>}
    </section>
  );
}

export async function loadResearchVersion(project: string, id: number) {
  return runtimeFetch<Version>(`/api/v1/projects/${project}/research/versions/${id}`);
}
