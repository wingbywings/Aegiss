"use client";

import { useEffect, useState } from "react";

import { useRouter } from "next/navigation";

import { DependencyList, dependencyError } from "@/components/console/task-dependencies";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import { issueLabel, type ResearchIssue, researchStatusLabel } from "@/lib/research-diff";
import { RuntimeAPIError, runtimeFetch, runtimeMutate, type TaskDependency } from "@/lib/runtime-api";

type Preview = {
  dependencies?: TaskDependency[];
  title?: string;
  source_version_id?: number;
  source_task_id?: number;
  collected_at?: string;
  baseline_version_id?: number;
  scope?: { products?: { id: string; name: string }[]; metrics?: { id: string; name: string }[] };
  legacy_note?: string;
};

export function ResearchContinue({
  project,
  versionId,
  artifactId,
  explorationId,
}: {
  project: string;
  versionId?: number;
  artifactId?: number;
  explorationId?: number;
}) {
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const router = useRouter();
  const [open, setOpen] = useState(false);
  const [preview, setPreview] = useState<Preview>();
  const [extra, setExtra] = useState("");

  const [addName, setAddName] = useState("");
  const [removeId, setRemoveId] = useState("");
  const [removeReason, setRemoveReason] = useState("");

  const [metricName, setMetricName] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function show() {
    setError("");
    try {
      const data = await runtimeMutate<Preview>(`/api/v1/projects/${project}/research/continue-preview`, {
        version_id: versionId,
        artifact_id: artifactId,
        exploration_id: explorationId,
      });
      setPreview(data);
      setRemoveId("");
      setRemoveReason("");
      setAddName("");
      setMetricName("");
      setOpen(true);
    } catch (err) {
      setError(
        dependencyError(err, zh) ||
          (err instanceof RuntimeAPIError ? err.message : t("无法读取来源版本", "Could not read the source version")),
      );
    }
  }

  async function start() {
    const subjects = preview?.scope?.products ?? [];
    const added = addName.trim();
    const removed = subjects.find((v) => v.id === removeId);
    if (
      (preview?.legacy_note && (!added || !metricName.trim())) ||
      (!added && removed && subjects.length === 1) ||
      (removed && !removeReason.trim()) ||
      (added && subjects.some((v) => v.name.toLowerCase() === added.toLowerCase()))
    ) {
      setError(
        t(
          "请保留至少一个对象，避免重名。移除时请填写原因，旧成果还需补录关注内容。",
          "Keep a unique subject, explain removals and supply a measure for older results.",
        ),
      );
      return;
    }
    setBusy(true);
    setError("");
    try {
      const created = await runtimeMutate<{ task: { id: number }; series: { id: number } }>(
        `/api/v1/projects/${project}/research/continue`,
        {
          version_id: versionId,
          artifact_id: artifactId,
          exploration_id: explorationId,
          extra_requirements: extra,
          add_products: added ? [{ id: "p-" + crypto.getRandomValues(new Uint32Array(3)).join("-"), name: added }] : [],
          remove_products: removed ? [{ id: removed.id, name: removed.name, reason: removeReason.trim() }] : [],
          metric_changes: preview?.legacy_note ? [{ id: "m1", name: metricName.trim() }] : [],
        },
      );
      router.push(`/tasks/?project=${project}&id=${created.task.id}`);
    } catch (err) {
      setError(
        dependencyError(err, zh) ||
          (err instanceof RuntimeAPIError ? err.message : t("无法创建下一期", "Could not start the next period")),
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="space-y-2">
      <Button size="sm" variant="outline" className="h-auto max-w-full whitespace-normal" onClick={show}>
        {t("基于本成果创建新的任务继续研究", "Create a new task to continue research from this result")}
      </Button>
      {error && (
        <p className="text-destructive text-xs" role="alert">
          {error}
        </p>
      )}
      {open && preview && (
        <div className="space-y-2 rounded border p-3 text-sm">
          {!preview.legacy_note && (
            <>
              <p>
                {t("将继承", "Will inherit")} {preview.title} · {t("版本", "version")} #
                {preview.source_version_id ?? "—"} · {t("来源任务", "source task")} #{preview.source_task_id ?? "—"}
              </p>
              <p className="text-muted-foreground">
                {t("上期采集时间", "Previous collection")} {preview.collected_at || "—"} ·{" "}
                {t("当前对比基准", "Baseline")} #{preview.baseline_version_id ?? "—"}
              </p>

              <p>
                {(preview.scope?.products ?? []).map((p) => p.name).join("、") ||
                  t("无结构化对象", "No structured objects")}
              </p>
              <p>
                {t("关注内容", "Measures")} · {preview.scope?.metrics?.map((v) => v.name).join("、") || "—"}
              </p>
            </>
          )}
          {preview.legacy_note && (
            <p className="text-amber-700">
              {zh
                ? preview.legacy_note
                : "Start a new series. Add a subject and a measure, then verify the source data."}
            </p>
          )}
          <DependencyList items={preview.dependencies} />
          {preview.legacy_note && (
            <div className="grid gap-2 md:grid-cols-2">
              <Input
                maxLength={96}
                value={metricName}
                onChange={(e) => setMetricName(e.target.value)}
                placeholder={t("补录关注内容", "Metric name to record")}
              />
            </div>
          )}
          <Input
            value={extra}
            onChange={(e) => setExtra(e.target.value)}
            placeholder={t("本期补充要求", "Requirements for this period")}
          />
          <div className="grid gap-2 md:grid-cols-2">
            <Input
              maxLength={96}
              value={addName}
              onChange={(e) => setAddName(e.target.value)}
              placeholder={t("新增研究对象", "New product name")}
            />
            {!preview.legacy_note && (
              <select
                aria-label={t("移除对象", "Remove subject")}
                value={removeId}
                className="h-9 rounded-lg border bg-background px-2"
                onChange={(e) => setRemoveId(e.target.value)}
              >
                <option value="">{t("保留全部对象", "Keep all subjects")}</option>
                {preview.scope?.products?.map((v) => (
                  <option value={v.id} key={v.id}>
                    {t("移除", "Remove")} {v.name}
                  </option>
                ))}
              </select>
            )}
            {removeId && (
              <Input
                value={removeReason}
                onChange={(e) => setRemoveReason(e.target.value)}
                placeholder={t("移除原因", "Removal reason")}
              />
            )}
          </div>
          <Button size="sm" disabled={busy} onClick={start}>
            {preview.legacy_note
              ? t("创建第一期任务", "Create first period")
              : t("创建下一期任务", "Create next period")}
          </Button>
        </div>
      )}
    </div>
  );
}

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
    <section className="space-y-2 rounded-lg border bg-card p-5 text-sm">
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
                <li key={item.path + "-" + item.code + "-" + item.message}>{issueLabel(item, zh)}</li>
              ))}
            </ul>
          )}
          {["validated", "accepted", "confirmed"].includes(version.status) && (
            <ResearchContinue project={project} versionId={version.id} explorationId={task} />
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
