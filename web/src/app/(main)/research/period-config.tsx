"use client";

import { useMemo, useState } from "react";

import {
  AlertTriangle,
  CheckCircle2,
  LoaderCircle,
  PencilLine,
  Plus,
  RefreshCw,
  ShieldAlert,
  X,
  Zap,
} from "lucide-react";

import { ModuleBlock, ModuleCard } from "@/components/console/detail-layout";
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
import { Textarea } from "@/components/ui/textarea";
import { useLocale } from "@/lib/locale";
import {
  type AdvancementMode,
  advancementModeLabel,
  type ContinuityMode,
  continuityModeLabel,
  effectiveSourceKind,
  KNOWN_RESEARCH_TOOLS,
  type SourceItem,
  type SourceKind,
  type SourceProbeResult,
  sourceKindLabel,
} from "@/lib/research-brief";
import { issueLabel, type ResearchIssue } from "@/lib/research-diff";
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

export type FrozenResearchScope = {
  objective?: string;
  deliverable_spec?: string;
  methodology?: string;
  record_key?: string;
  continuity_mode?: ContinuityMode;
  advancement_mode?: AdvancementMode;
  turbo_mode?: boolean;
  sources?: SourceItem[];
};

export type ResearchPeriodConfigPeriod = {
  id: number;
  period_no: number;
  status: string;
  task_status?: string;
  task_revision?: number;
  extra_requirements?: string;
  frozen_input?: {
    title?: string;
    scope?: FrozenResearchScope;
    extra_requirements?: string;
  };
};

export type ResearchPeriodConfigVersion = {
  id: number;
  period_id: number;
  revision: number;
  status: string;
  baseline_blockers?: ResearchIssue[];
};

export function ResearchPeriodConfig({
  project,
  seriesId,
  seriesTitle,
  seriesTurboMode,
  periods,
  versions,
  onUpdated,
}: {
  project: string;
  seriesId: number;
  seriesTitle: string;
  seriesTurboMode?: boolean;
  periods: ResearchPeriodConfigPeriod[];
  versions: ResearchPeriodConfigVersion[];
  onUpdated: () => Promise<void> | void;
}) {
  const zh = useLocale().locale === "zh";
  const t = (cn: string, en: string) => (zh ? cn : en);
  const [selectedPeriodId, setSelectedPeriodId] = useState<number>(() => periods.at(-1)?.id ?? 0);
  const activePeriod = periods.find((p) => p.id === selectedPeriodId) ?? periods.at(-1);

  const periodVersions = useMemo(
    () => versions.filter((v) => v.period_id === activePeriod?.id),
    [versions, activePeriod?.id],
  );
  const latestVersion = periodVersions.at(-1);
  const hasConfirmed = periodVersions.some((v) => v.status === "confirmed");
  const isDraft = latestVersion?.status === "draft" && latestVersion.revision === activePeriod?.task_revision;

  const frozen = activePeriod?.frozen_input;
  const scope = frozen?.scope;
  const sources = scope?.sources ?? [];
  const objective = scope?.objective ?? "";
  const deliverableSpec = scope?.deliverable_spec ?? "";
  const methodology = scope?.methodology || frozen?.extra_requirements || activePeriod?.extra_requirements || "";

  const blockedSources = useMemo(() => {
    const map = new Map<string, ResearchIssue[]>();
    for (const issue of latestVersion?.baseline_blockers ?? []) {
      if (issue.code === "required_source") {
        const matched = issue.message.match(/\bs\d+\b|\b[A-Za-z][A-Za-z0-9._-]{0,63}$/);
        if (matched) {
          const key = matched[0];
          const prev = map.get(key) ?? [];
          prev.push(issue);
          map.set(key, prev);
        }
      }
    }
    return map;
  }, [latestVersion?.baseline_blockers]);

  const [editOpen, setEditOpen] = useState(false);
  const [editTitle, setEditTitle] = useState("");
  const [editObjective, setEditObjective] = useState("");
  const [editDeliverable, setEditDeliverable] = useState("");
  const [editMethodology, setEditMethodology] = useState("");
  const [editRecordKey, setEditRecordKey] = useState("");
  const [editContinuity, setEditContinuity] = useState<ContinuityMode>("carryover");
  const [editAdvancement, setEditAdvancement] = useState<AdvancementMode>("auto");
  const [editTurboMode, setEditTurboMode] = useState(false);
  const [editSources, setEditSources] = useState<SourceItem[]>([]);
  const [busy, setBusy] = useState(false);
  const [turboBusy, setTurboBusy] = useState(false);
  const [revalidating, setRevalidating] = useState(false);
  const [probing, setProbing] = useState(false);
  const [probes, setProbes] = useState<Record<string, SourceProbeResult>>({});
  const [notice, setNotice] = useState<{ ok: boolean; text: string } | null>(null);
  const [error, setError] = useState("");

  if (!activePeriod) return null;

  const effectiveTurbo = seriesTurboMode ?? Boolean(scope?.turbo_mode);

  async function toggleSeriesTurbo() {
    if (turboBusy || busy) return;
    const next = !effectiveTurbo;
    if (
      next &&
      !window.confirm(
        t(
          "确认开启该连续研究系列的 Turbo 模式？开启后将同步至进行中/已暂停的当期任务，并由后续期次与定时计划自动继承；仍严格受已勾选工具权限与硬安全红线限制。",
          "Enable Turbo mode for this continuous research series? It syncs to active/paused tasks immediately and applies to all future periods and scheduled runs within enabled tool permissions.",
        ),
      )
    ) {
      return;
    }
    setTurboBusy(true);
    setError("");
    setNotice(null);
    try {
      await runtimeMutate(`/api/v1/projects/${project}/research/${seriesId}/turbo`, { turbo_mode: next }, "PATCH");
      setNotice({
        ok: true,
        text: next
          ? t(
              "已开启系列 Turbo 模式（已同步至进行中/已暂停任务，后续期次与定时计划自动继承）。",
              "Series Turbo mode enabled (synced to active/paused tasks and inherited by future periods).",
            )
          : t(
              "已关闭系列 Turbo 模式（已同步至进行中/已暂停任务，后续期次恢复默认审批策略）。",
              "Series Turbo mode disabled (synced to active/paused tasks; future periods follow default policies).",
            ),
      });
      await onUpdated();
    } catch {
      setError(t("切换 Turbo 模式失败，请稍后重试。", "Failed to toggle series Turbo mode."));
    } finally {
      setTurboBusy(false);
    }
  }

  function openEditor() {
    setEditTitle(frozen?.title || seriesTitle);
    setEditObjective(objective);
    setEditDeliverable(deliverableSpec);
    setEditMethodology(methodology);
    setEditRecordKey(scope?.record_key ?? "");
    setEditContinuity(scope?.continuity_mode === "independent" ? "independent" : "carryover");
    setEditAdvancement(scope?.advancement_mode === "manual" ? "manual" : "auto");
    setEditTurboMode(Boolean(scope?.turbo_mode));
    setEditSources(
      sources.map((s) => ({
        ...s,
        kind: effectiveSourceKind(s),
        required: effectiveSourceKind(s) === "reference" ? false : s.required,
      })),
    );
    setProbes({});
    setError("");
    setEditOpen(true);
  }

  async function probe(targetSources: SourceItem[]) {
    const webpageItems = targetSources.filter((s) => effectiveSourceKind(s) === "webpage" && s.url?.trim());
    if (!webpageItems.length || probing) return;
    setProbing(true);
    setError("");
    try {
      const res = await runtimeFetch<{ results: SourceProbeResult[] }>(
        `/api/v1/projects/${project}/research/probe-sources`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            sources: webpageItems.map((s, idx) => ({
              id: s.id || `p${idx}`,
              url: s.url?.trim(),
              kind: "webpage",
            })),
          }),
        },
      );
      const next: Record<string, SourceProbeResult> = {};
      for (const r of res.results ?? []) {
        if (r.url) next[r.url] = r;
      }
      setProbes(next);
    } catch {
      setError(t("网页可达性检测失败，请稍后重试。", "Failed to probe webpage reachability."));
    } finally {
      setProbing(false);
    }
  }

  async function save() {
    if (!activePeriod || busy) return;
    setBusy(true);
    setError("");
    setNotice(null);
    try {
      const cleanedSources = editSources
        .map((s, idx) => {
          const kind = effectiveSourceKind(s);
          const url = s.url?.trim() || "";
          const tool = s.tool?.trim() || "";
          const label = s.label?.trim() || "";
          return {
            id: s.id?.trim() || `s${idx + 1}`,
            kind,
            ...(url ? { url } : {}),
            ...(tool ? { tool } : {}),
            ...(label ? { label } : {}),
            required: kind === "reference" ? false : Boolean(s.required),
            ...(s.waived ? { waived: true, waived_reason: s.waived_reason?.trim() || "" } : { waived: false }),
          };
        })
        .filter((s) => Boolean(s.url || s.tool || s.label));

      await runtimeMutate(
        `/api/v1/projects/${project}/research/${seriesId}/periods/${activePeriod.id}`,
        {
          title: editTitle.trim(),
          objective: editObjective.trim(),
          deliverable_spec: editDeliverable.trim(),
          methodology: editMethodology.trim(),
          record_key: editRecordKey.trim(),
          continuity_mode: editContinuity,
          advancement_mode: editAdvancement,
          turbo_mode: editTurboMode,
          sources: cleanedSources,
          extra_requirements: editMethodology.trim(),
        },
        "PATCH",
      );
      setEditOpen(false);
      setNotice({
        ok: true,
        text: t("配置已保存，研究范围已更新。", "Configuration saved and period scope updated."),
      });
      await onUpdated();
    } catch (err) {
      setError(
        err instanceof RuntimeAPIError && err.code === "baseline_conflict"
          ? t("该期已确认为正式版本，不能修改配置。", "Confirmed periods cannot be edited.")
          : err instanceof RuntimeAPIError
            ? err.message
            : t("保存失败，请检查字段格式（如 URL 不含参数或工具名合法）。", "Save failed. Check field formats."),
      );
    } finally {
      setBusy(false);
    }
  }

  async function revalidate() {
    if (!activePeriod || revalidating) return;
    setRevalidating(true);
    setError("");
    setNotice(null);
    try {
      const res = await runtimeFetch<{ version?: { id: number; status: string }; validation?: { ok?: boolean } }>(
        `/api/v1/projects/${project}/research/${seriesId}/periods/${activePeriod.id}/revalidate`,
        { method: "POST" },
      );
      if (res.validation?.ok) {
        setNotice({
          ok: true,
          text: t(
            `草稿重校验通过，已生成 V${res.version?.id ?? ""}（已校验）。`,
            `Revalidation passed: version V${res.version?.id ?? ""} is now validated.`,
          ),
        });
      } else {
        setNotice({
          ok: false,
          text: t("重校验已完成，但仍存在未解决的问题。", "Revalidation still has open issues."),
        });
      }
      await onUpdated();
    } catch (err) {
      if (err instanceof RuntimeAPIError && err.status === 422) {
        setNotice({
          ok: false,
          text: t("重校验未通过：仍有必查来源或字段缺口。", "Revalidation failed: required gaps remain."),
        });
        await onUpdated();
      } else {
        setError(t("重校验失败，请确认当前期最新成果是可重校验的草稿。", "Could not revalidate latest draft."));
      }
    } finally {
      setRevalidating(false);
    }
  }

  async function quickWaiveAndRevalidate(sourceId: string) {
    if (!activePeriod || busy || revalidating || hasConfirmed) return;
    setBusy(true);
    setError("");
    setNotice(null);
    try {
      const nextSources = sources.map((s) =>
        s.id === sourceId
          ? {
              ...s,
              kind: effectiveSourceKind(s),
              waived: true,
              waived_reason: s.waived_reason || t("操作者豁免（外部站点阻断/已由其他工具覆盖）", "Waived by operator"),
            }
          : { ...s, kind: effectiveSourceKind(s) },
      );
      await runtimeMutate(
        `/api/v1/projects/${project}/research/${seriesId}/periods/${activePeriod.id}`,
        { sources: nextSources },
        "PATCH",
      );
      if (isDraft) {
        await runtimeFetch(`/api/v1/projects/${project}/research/${seriesId}/periods/${activePeriod.id}/revalidate`, {
          method: "POST",
        }).catch(() => undefined);
      }
      setNotice({
        ok: true,
        text: t(`已豁免来源 ${sourceId}${isDraft ? " 并触发重校验" : ""}。`, `Waived source ${sourceId}.`),
      });
      await onUpdated();
    } catch {
      setError(t("快速豁免失败，请稍后重试。", "Quick waive failed."));
    } finally {
      setBusy(false);
    }
  }

  const selectClass = "h-9 rounded-md border bg-background px-2 text-sm";

  return (
    <ModuleCard
      tone="indigo"
      title={t("研究配置与来源详情", "Scope & sources")}
      actions={
        <div className="flex flex-wrap items-center gap-2">
          {periods.length > 1 && (
            <select
              aria-label={t("选择期次", "Select period")}
              className={selectClass}
              value={activePeriod.id}
              onChange={(e) => setSelectedPeriodId(Number(e.target.value))}
            >
              {periods.map((p) => (
                <option key={p.id} value={p.id}>
                  {t(`第 ${p.period_no} 期`, `Period ${p.period_no}`)}
                </option>
              ))}
            </select>
          )}
          {isDraft && (
            <Button size="sm" variant="outline" disabled={revalidating || busy} onClick={() => void revalidate()}>
              {revalidating ? <LoaderCircle className="animate-spin" /> : <RefreshCw />}
              {t("重校验草稿", "Revalidate draft")}
            </Button>
          )}
          {!hasConfirmed ? (
            <Button size="sm" variant="outline" disabled={busy} onClick={openEditor}>
              <PencilLine />
              {t("编辑配置", "Edit scope")}
            </Button>
          ) : (
            <Badge variant="outline" className="text-muted-foreground text-xs">
              {t("本期已确认 · 范围只读", "Confirmed · Scope locked")}
            </Badge>
          )}
        </div>
      }
    >
      {notice && (
        <p
          role="status"
          className={`flex items-center gap-1.5 rounded-lg border px-3 py-2 text-xs ${
            notice.ok
              ? "border-emerald-300/80 bg-emerald-50/80 text-emerald-800 dark:border-emerald-400/30 dark:bg-emerald-500/10 dark:text-emerald-200"
              : "border-amber-300/80 bg-amber-50/80 text-amber-900 dark:border-amber-400/30 dark:bg-amber-500/10 dark:text-amber-200"
          }`}
        >
          {notice.ok ? <CheckCircle2 className="size-3.5 shrink-0" /> : <AlertTriangle className="size-3.5 shrink-0" />}
          {notice.text}
        </p>
      )}
      {error && (
        <p role="alert" className="text-destructive text-xs">
          {error}
        </p>
      )}

      <div className="grid gap-3 text-sm sm:grid-cols-4">
        <ModuleBlock title={t("延续模式", "Continuity")}>
          <p className="font-medium">{continuityModeLabel(scope?.continuity_mode, zh)}</p>
        </ModuleBlock>
        <ModuleBlock title={t("推进策略", "Advancement")}>
          <p className="font-medium">{advancementModeLabel(scope?.advancement_mode, zh)}</p>
        </ModuleBlock>
        <ModuleBlock title={t("Turbo 模式", "Turbo mode")}>
          <div className="flex flex-wrap items-center gap-2 font-medium">
            {effectiveTurbo ? (
              <Badge
                variant="secondary"
                className="gap-1 bg-amber-100 text-amber-900 dark:bg-amber-950 dark:text-amber-200"
              >
                <Zap className="size-3" />
                {t("已开启", "Enabled")}
              </Badge>
            ) : (
              <span className="text-muted-foreground">{t("未开启", "Off")}</span>
            )}
            <Button
              type="button"
              size="sm"
              variant={effectiveTurbo ? "outline" : "secondary"}
              className="h-7 gap-1 px-2 text-xs"
              disabled={turboBusy || busy}
              onClick={() => void toggleSeriesTurbo()}
            >
              {turboBusy ? <LoaderCircle className="size-3.5 animate-spin" /> : <Zap className="size-3.5" />}
              {effectiveTurbo ? t("关闭 Turbo", "Disable Turbo") : t("开启 Turbo", "Enable Turbo")}
            </Button>
          </div>
          <p className="mt-1 text-muted-foreground text-xs">
            {t(
              "系列级开关：即时同步进行中/已暂停任务，并自动继承到后续所有期次。",
              "Series-level switch: syncs to active/paused tasks and inherits into future periods.",
            )}
          </p>
        </ModuleBlock>
        <ModuleBlock title={t("结构化去重键", "Record key")}>
          <p className="font-mono text-xs">{scope?.record_key || t("未设置（自由报告）", "None (freeform)")}</p>
        </ModuleBlock>
      </div>

      <ModuleBlock title={t("研究目标", "Objective")}>
        <p className="whitespace-pre-wrap break-words text-sm">{objective || "—"}</p>
      </ModuleBlock>

      {deliverableSpec && (
        <ModuleBlock title={t("每期交付要求", "Deliverable specification")}>
          <p className="whitespace-pre-wrap break-words text-sm">{deliverableSpec}</p>
        </ModuleBlock>
      )}

      {methodology && (
        <ModuleBlock title={t("方法与约束", "Methodology & constraints")}>
          <p className="whitespace-pre-wrap break-words text-sm">{methodology}</p>
        </ModuleBlock>
      )}

      <ModuleBlock title={t(`信息来源（${sources.length}）`, `Sources (${sources.length})`)}>
        {sources.length === 0 ? (
          <p className="text-muted-foreground text-xs">{t("未声明固定来源", "No fixed sources declared")}</p>
        ) : (
          <ul className="space-y-2 text-xs">
            {sources.map((s, idx) => {
              const kind = effectiveSourceKind(s);
              const blocked = s.id ? blockedSources.get(s.id) : undefined;
              return (
                <li
                  key={s.id ?? idx}
                  className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-background/70 bg-background/75 p-2.5 dark:border-white/10 dark:bg-background/40"
                >
                  <div className="min-w-0 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-mono text-muted-foreground">{s.id}</span>
                      <Badge variant="outline">{sourceKindLabel(kind, zh)}</Badge>
                      <Badge variant="outline">
                        {s.waived
                          ? t("已豁免", "Waived")
                          : s.required && kind !== "reference"
                            ? t("必查", "Required")
                            : t("可选", "Optional")}
                      </Badge>
                      <span className="wrap-anywhere font-medium">{s.tool || s.url || s.label}</span>
                    </div>
                    {s.label && s.label !== (s.tool || s.url) && <p className="text-muted-foreground">{s.label}</p>}
                    {s.waived && s.waived_reason && (
                      <p className="text-amber-700 dark:text-amber-300">{s.waived_reason}</p>
                    )}
                    {blocked && !s.waived && (
                      <p className="flex items-center gap-1 text-destructive">
                        <ShieldAlert className="size-3.5 shrink-0" />
                        {blocked.map((i) => issueLabel(i, zh)).join(" · ")}
                      </p>
                    )}
                  </div>
                  {s.id && !s.waived && !hasConfirmed && s.required && kind !== "reference" && (
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={busy || revalidating}
                      onClick={() => void quickWaiveAndRevalidate(s.id as string)}
                    >
                      {t("本期豁免", "Waive")}
                    </Button>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </ModuleBlock>

      <Dialog open={editOpen} onOpenChange={(o) => !busy && setEditOpen(o)}>
        <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-3xl">
          <DialogHeader>
            <DialogTitle>{t("编辑本期研究配置", "Edit period scope")}</DialogTitle>
            <DialogDescription>
              {t(
                "仅限尚未确认为正式版本的期次。保存后将同步更新本期冻结配置。",
                "Only unconfirmed periods can be edited.",
              )}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-4 text-sm">
            <label htmlFor="cfg-title" className="block space-y-1">
              <span className="font-medium">{t("主题", "Title")}</span>
              <Input id="cfg-title" value={editTitle} maxLength={160} onChange={(e) => setEditTitle(e.target.value)} />
            </label>
            <label htmlFor="cfg-objective" className="block space-y-1">
              <span className="font-medium">{t("研究目标", "Objective")}</span>
              <Textarea
                id="cfg-objective"
                rows={3}
                value={editObjective}
                maxLength={2000}
                onChange={(e) => setEditObjective(e.target.value)}
              />
            </label>
            <label htmlFor="cfg-deliverable" className="block space-y-1">
              <span className="font-medium">{t("交付要求", "Deliverable spec")}</span>
              <Textarea
                id="cfg-deliverable"
                rows={4}
                value={editDeliverable}
                maxLength={4000}
                onChange={(e) => setEditDeliverable(e.target.value)}
              />
            </label>
            <label htmlFor="cfg-methodology" className="block space-y-1">
              <span className="font-medium">{t("方法与约束", "Methodology")}</span>
              <Textarea
                id="cfg-methodology"
                rows={4}
                value={editMethodology}
                maxLength={8000}
                onChange={(e) => setEditMethodology(e.target.value)}
              />
            </label>
            <div className="grid gap-3 sm:grid-cols-3">
              <label className="space-y-1">
                <span className="font-medium">{t("延续模式", "Continuity")}</span>
                <select
                  className="h-9 w-full rounded-md border bg-background px-2 text-sm"
                  value={editContinuity}
                  onChange={(e) => setEditContinuity(e.target.value as ContinuityMode)}
                >
                  <option value="carryover">{t("延续上期上下文", "Carryover")}</option>
                  <option value="independent">{t("每期独立执行", "Independent")}</option>
                </select>
              </label>
              <label className="space-y-1">
                <span className="font-medium">{t("推进策略", "Advancement")}</span>
                <select
                  className="h-9 w-full rounded-md border bg-background px-2 text-sm"
                  value={editAdvancement}
                  onChange={(e) => setEditAdvancement(e.target.value as AdvancementMode)}
                >
                  <option value="auto">{t("自动推进", "Auto-advance")}</option>
                  <option value="manual">{t("人工确认基线", "Manual gate")}</option>
                </select>
              </label>
              <label htmlFor="cfg-record-key" className="space-y-1">
                <span className="font-medium">{t("去重键", "Record key")}</span>
                <Input
                  id="cfg-record-key"
                  value={editRecordKey}
                  maxLength={64}
                  placeholder="pair_key"
                  onChange={(e) => setEditRecordKey(e.target.value)}
                />
              </label>
            </div>

            <label className="flex cursor-pointer items-start gap-3 rounded-lg border border-amber-300/70 bg-amber-50/60 p-3 text-sm dark:border-amber-500/30 dark:bg-amber-500/10">
              <input
                type="checkbox"
                className="mt-1 size-4 accent-amber-600"
                checked={editTurboMode}
                disabled={busy}
                onChange={(e) => setEditTurboMode(e.target.checked)}
              />
              <span className="space-y-0.5">
                <span className="flex items-center gap-1.5 font-medium text-amber-950 dark:text-amber-100">
                  <Zap className="size-4 text-amber-600 dark:text-amber-400" />
                  {t("Turbo 模式（自主交易 / 套利）", "Turbo mode (autonomous trading)")}
                </span>
                <span className="block text-muted-foreground text-xs">
                  {t(
                    "开启后将同步更新当期关联任务（若仍在运行或已暂停），并由后续期次继承。仍严格受已勾选工具权限与硬安全红线限制。",
                    "Syncs immediately to the active/paused period task and inherits into future periods. Still limited to enabled tool permissions and hard deny rules.",
                  )}
                </span>
              </span>
            </label>

            <div className="space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="font-medium">{t("信息来源", "Sources")}</span>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={probing}
                  onClick={() => void probe(editSources)}
                >
                  {probing ? <LoaderCircle className="animate-spin" /> : null}
                  {t("检测网页可达性", "Probe reachability")}
                </Button>
              </div>
              <datalist id={`edit-tools-${seriesId}`}>
                {KNOWN_RESEARCH_TOOLS.map((tool) => (
                  <option key={tool} value={tool} />
                ))}
              </datalist>
              {editSources.map((s, i) => {
                const kind = effectiveSourceKind(s);
                const pr = s.url?.trim() ? probes[s.url.trim()] : undefined;
                const patch = (p: Partial<SourceItem>) =>
                  setEditSources((prev) => prev.map((row, j) => (j === i ? { ...row, ...p } : row)));
                return (
                  <div key={s.id ?? i} className="space-y-2 rounded-lg border p-2.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <select
                        className="h-8 rounded-md border bg-background px-2 text-xs"
                        value={kind}
                        onChange={(e) => {
                          const nextKind = e.target.value as SourceKind;
                          patch({
                            kind: nextKind,
                            required: nextKind === "reference" ? false : (s.required ?? true),
                          });
                        }}
                      >
                        <option value="tool">{t("领域工具", "Tool")}</option>
                        <option value="webpage">{t("网页核验", "Webpage")}</option>
                        <option value="reference">{t("仅参考", "Reference")}</option>
                      </select>
                      {kind === "tool" ? (
                        <Input
                          list={`edit-tools-${seriesId}`}
                          className="h-8 min-w-[140px] flex-1 text-xs"
                          value={s.tool ?? ""}
                          onChange={(e) => patch({ tool: e.target.value })}
                        />
                      ) : (
                        <Input
                          className="h-8 min-w-[180px] flex-1 text-xs"
                          value={s.url ?? ""}
                          onChange={(e) => patch({ url: e.target.value })}
                        />
                      )}
                      <label className="flex items-center gap-1 text-xs">
                        <input
                          type="checkbox"
                          disabled={kind === "reference"}
                          checked={kind === "reference" ? false : Boolean(s.required)}
                          onChange={(e) => patch({ required: e.target.checked })}
                        />
                        {t("必查", "Required")}
                      </label>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        className="size-7"
                        onClick={() => setEditSources((prev) => prev.filter((_, j) => j !== i))}
                      >
                        <X className="size-3.5" />
                      </Button>
                    </div>
                    {kind === "webpage" && pr && (
                      <p className={`text-xs ${pr.ok ? "text-emerald-700" : "text-amber-700"}`}>
                        {pr.ok ? `HTTP ${pr.http_status ?? 200}` : pr.warning}
                      </p>
                    )}
                  </div>
                );
              })}
              <div className="flex flex-wrap gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() =>
                    setEditSources((prev) => [
                      ...prev,
                      { id: `s${prev.length + 1}`, kind: "tool", tool: "", required: true },
                    ])
                  }
                >
                  <Plus />
                  {t("添加工具", "Add tool")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() =>
                    setEditSources((prev) => [
                      ...prev,
                      { id: `s${prev.length + 1}`, kind: "webpage", url: "", required: true },
                    ])
                  }
                >
                  <Plus />
                  {t("添加网页", "Add webpage")}
                </Button>
              </div>
            </div>
            {error && <p className="text-destructive text-xs">{error}</p>}
          </div>
          <DialogFooter>
            <Button variant="outline" disabled={busy} onClick={() => setEditOpen(false)}>
              {t("取消", "Cancel")}
            </Button>
            <Button disabled={busy} onClick={() => void save()}>
              {busy ? <LoaderCircle className="animate-spin" /> : null}
              {t("保存配置", "Save")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </ModuleCard>
  );
}
