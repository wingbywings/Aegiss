"use client";

import { useEffect, useState } from "react";

import { useRouter } from "next/navigation";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import { researchStatusLabel } from "@/lib/research-diff";
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

type Preview = {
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
  const [addId, setAddId] = useState("");
  const [addName, setAddName] = useState("");
  const [removeId, setRemoveId] = useState("");
  const [removeReason, setRemoveReason] = useState("");
  const [metricId, setMetricId] = useState("price");
  const [metricName, setMetricName] = useState("Price");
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
      setOpen(true);
    } catch (err) {
      setError(
        err instanceof RuntimeAPIError ? err.message : t("无法读取来源版本", "Could not read the source version"),
      );
    }
  }

  async function start() {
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
          add_products: addId ? [{ id: addId, name: addName || addId }] : [],
          remove_products: removeId ? [{ id: removeId, name: removeId, reason: removeReason }] : [],
          metric_changes: preview?.legacy_note && metricId ? [{ id: metricId, name: metricName || metricId }] : [],
        },
      );
      router.push(`/tasks/?project=${project}&id=${created.task.id}`);
    } catch (err) {
      setError(err instanceof RuntimeAPIError ? err.message : t("无法创建下一期", "Could not start the next period"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="space-y-2">
      <Button size="sm" variant="outline" onClick={show}>
        {t("基于此版本继续", "Continue from this version")}
      </Button>
      {error && (
        <p className="text-destructive text-xs" role="alert">
          {error}
        </p>
      )}
      {open && preview && (
        <div className="space-y-2 rounded border p-3 text-sm">
          <p>
            {t("将继承", "Will inherit")} {preview.title} · {t("版本", "version")} #{preview.source_version_id ?? "—"} ·{" "}
            {t("来源任务", "source task")} #{preview.source_task_id ?? "—"}
          </p>
          <p className="text-muted-foreground">
            {t("上期采集时间", "Previous collection")} {preview.collected_at || "—"} · {t("当前基线", "Baseline")} #
            {preview.baseline_version_id ?? "—"}
          </p>
          <p>
            {(preview.scope?.products ?? []).map((p) => p.name).join("、") ||
              t("无结构化对象", "No structured objects")}
          </p>
          {preview.legacy_note && <p className="text-amber-700">{preview.legacy_note}</p>}
          {preview.legacy_note && (
            <div className="grid gap-2 md:grid-cols-2">
              <Input
                value={metricId}
                onChange={(e) => setMetricId(e.target.value)}
                placeholder={t("补录指标 ID", "Metric ID to record")}
              />
              <Input
                value={metricName}
                onChange={(e) => setMetricName(e.target.value)}
                placeholder={t("补录指标名称", "Metric name to record")}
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
              value={addId}
              onChange={(e) => setAddId(e.target.value)}
              placeholder={t("新增产品 ID", "New product ID")}
            />
            <Input
              value={addName}
              onChange={(e) => setAddName(e.target.value)}
              placeholder={t("新增产品名称", "New product name")}
            />
            <Input
              value={removeId}
              onChange={(e) => setRemoveId(e.target.value)}
              placeholder={t("移除产品 ID", "Remove product ID")}
            />
            <Input
              value={removeReason}
              onChange={(e) => setRemoveReason(e.target.value)}
              placeholder={t("移除原因", "Removal reason")}
            />
          </div>
          <Button size="sm" disabled={busy} onClick={start}>
            {t("创建下一期任务", "Create next period")}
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
    period?: { id: number; period_no: number; source_version_id?: number };
    version?: Version;
  }>();
  const [error, setError] = useState("");
  useEffect(() => {
    runtimeFetch<typeof data>(`/api/v1/explorations/${task}/research`)
      .then(setData)
      .catch(() => setError(zh ? "无法读取连续研究状态" : "Could not load research status"));
  }, [task, zh]);
  if (!data?.period) return null;
  const version = data.version;
  return (
    <section className="space-y-2 rounded-lg border bg-card p-5 text-sm">
      <h2 className="font-semibold">
        {t("连续研究", "Continuous research")} · {data.series?.title} · {t("第", "Period")} {data.period.period_no}
      </h2>
      <p>
        {t("来源版本", "Source version")} #{data.period.source_version_id ?? "—"} · {t("当前基线", "Baseline")} #
        {data.series?.baseline_version_id ?? "—"}
      </p>
      {version && (
        <>
          <p>
            {t("本期成果", "This period")} #{version.id} · {researchStatusLabel(version.status, zh)}
          </p>
          {!!version.baseline_blockers?.length && (
            <ul className="list-disc pl-5 text-destructive">
              {version.baseline_blockers.map((item) => (
                <li key={item.message}>{item.message}</li>
              ))}
            </ul>
          )}
          <ResearchContinue project={project} versionId={version.id} explorationId={task} />
          <a
            className="underline"
            href={`/research/?series=${data.series?.id}&to=${version.id}&from=${data.series?.baseline_version_id ?? ""}`}
          >
            {t("查看差异与基线", "Open diff and baseline")}
          </a>
        </>
      )}
      {error && <p role="alert">{error}</p>}
    </section>
  );
}

type Version = { id: number; status: string; baseline_blockers?: { message: string }[] };

export async function loadResearchVersion(project: string, id: number) {
  return runtimeFetch<Version>(`/api/v1/projects/${project}/research/versions/${id}`);
}
