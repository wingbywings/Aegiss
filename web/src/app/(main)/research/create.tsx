"use client";

import { useRef, useState } from "react";

import { ArrowLeft, Check, ClipboardList, LoaderCircle, MessageSquare, PencilLine, Plus, X, Zap } from "lucide-react";

import { BackButton } from "@/components/console/detail-layout";
import { choices, DependencyPicker, dependencyError, type Selected } from "@/components/console/task-dependencies";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { newIdempotencyKey } from "@/lib/idempotency-key";
import { useLocale } from "@/lib/locale";
import {
  type AdvancementMode,
  advancementModeLabel,
  type Brief,
  briefError,
  type ContinuityMode,
  cadenceLabel,
  continuityModeLabel,
  effectiveSourceKind,
  emptyBrief,
  KNOWN_RESEARCH_TOOLS,
  normalizeBrief,
  type SourceItem,
  type SourceKind,
  type SourceProbeResult,
  sourceKindLabel,
} from "@/lib/research-brief";
import { createConversation, RuntimeAPIError, runtimeFetch, sendConversationMessage } from "@/lib/runtime-api";

import { CadenceFields } from "./cadence";

type Branch = "choose" | "planner" | "form";

function SourceRows({
  project,
  items,
  set,
  zh,
}: {
  project: string;
  items: SourceItem[];
  set: (v: SourceItem[]) => void;
  zh: boolean;
}) {
  const t = (cn: string, en: string) => (zh ? cn : en);
  const [probing, setProbing] = useState(false);
  const [probes, setProbes] = useState<Record<string, SourceProbeResult>>({});
  const [probeError, setProbeError] = useState("");
  const datalistId = `known-research-tools-${project}`;
  async function probe() {
    const webpageItems = items
      .map((item, idx) => ({ item, idx, kind: effectiveSourceKind(item) }))
      .filter((x) => x.kind === "webpage" && x.item.url?.trim());
    if (!webpageItems.length || probing) return;
    setProbing(true);
    setProbeError("");
    try {
      const res = await runtimeFetch<{ results: SourceProbeResult[] }>(
        `/api/v1/projects/${project}/research/probe-sources`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            sources: webpageItems.map((x) => ({
              id: `row-${x.idx}`,
              url: x.item.url?.trim(),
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
      setProbeError(t("网页可达性检测失败，请稍后重试。", "Failed to probe webpage reachability."));
    } finally {
      setProbing(false);
    }
  }
  const hasWebpage = items.some((item) => effectiveSourceKind(item) === "webpage" && item.url?.trim());
  return (
    <fieldset className="min-w-0 space-y-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <legend className="font-medium">{t("信息来源（选填）", "Sources (optional)")}</legend>
        {hasWebpage && (
          <Button type="button" variant="outline" size="sm" disabled={probing} onClick={() => void probe()}>
            {probing ? <LoaderCircle className="animate-spin" /> : null}
            {t("检测网页可达性", "Probe reachability")}
          </Button>
        )}
      </div>
      <p className="text-muted-foreground text-xs">
        {t(
          "已走领域工具/SDK 采集的数据请选「领域工具」或「仅参考」，避免将带反爬拦截（403/429）的官网首页设为网页必查。",
          "For data fetched via domain SDKs/native tools, choose Domain tool or Reference to avoid 403/429 WAF blocks on portal homepages.",
        )}
      </p>
      <datalist id={datalistId}>
        {KNOWN_RESEARCH_TOOLS.map((tool) => (
          <option key={tool} value={tool} />
        ))}
      </datalist>
      {items.map((item, i) => {
        const kind = effectiveSourceKind(item);
        const probeResult = item.url?.trim() ? probes[item.url.trim()] : undefined;
        const patchItem = (patch: Partial<SourceItem>) =>
          set(items.map((row, j) => (j === i ? { ...row, ...patch } : row)));
        return (
          <div key={i} className="space-y-2 rounded-lg border bg-muted/30 p-3">
            <div className="flex flex-wrap items-center gap-2">
              <select
                aria-label={t(`来源类型 ${i + 1}`, `Source kind ${i + 1}`)}
                className="h-9 rounded-md border bg-background px-2 text-xs"
                value={kind}
                onChange={(e) => {
                  const nextKind = e.target.value as SourceKind;
                  patchItem({
                    kind: nextKind,
                    required: nextKind === "reference" ? false : (item.required ?? true),
                  });
                }}
              >
                <option value="tool">{t("领域工具 (tool)", "Domain tool (tool)")}</option>
                <option value="webpage">{t("网页核验 (webpage)", "Webpage (webpage)")}</option>
                <option value="reference">{t("仅参考 (reference)", "Reference (reference)")}</option>
              </select>
              {kind === "tool" ? (
                <Input
                  list={datalistId}
                  className="h-9 min-w-[160px] flex-1"
                  aria-label={t(`工具名称 ${i + 1}`, `Tool name ${i + 1}`)}
                  value={item.tool ?? ""}
                  maxLength={64}
                  placeholder={t("例如 kalshi_market", "e.g. kalshi_market")}
                  onChange={(e) => patchItem({ tool: e.target.value })}
                />
              ) : (
                <Input
                  className="h-9 min-w-[200px] flex-1"
                  aria-label={t(`来源网址 ${i + 1}`, `Source URL ${i + 1}`)}
                  value={item.url ?? ""}
                  maxLength={512}
                  placeholder="https://"
                  onChange={(e) => patchItem({ url: e.target.value })}
                />
              )}
              <label className="flex shrink-0 items-center gap-1.5 text-xs">
                <input
                  type="checkbox"
                  disabled={kind === "reference"}
                  checked={kind === "reference" ? false : (item.required ?? true)}
                  onChange={(e) => patchItem({ required: e.target.checked })}
                />
                {t("必查", "Required")}
              </label>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="size-8 shrink-0"
                aria-label={t(`删除信息来源 ${i + 1}`, `Remove source ${i + 1}`)}
                onClick={() => set(items.filter((_, j) => j !== i))}
              >
                <X />
              </Button>
            </div>
            <div className="flex flex-wrap gap-2">
              {kind === "tool" && (
                <Input
                  className="h-8 min-w-[180px] flex-1 text-xs"
                  aria-label={t(`来源网址（可选） ${i + 1}`, `Optional URL ${i + 1}`)}
                  value={item.url ?? ""}
                  maxLength={512}
                  placeholder={t("关联网址（选填，https://）", "Related URL (optional, https://)")}
                  onChange={(e) => patchItem({ url: e.target.value })}
                />
              )}
              <Input
                className="h-8 min-w-[160px] flex-1 text-xs"
                aria-label={t(`备注 ${i + 1}`, `Label ${i + 1}`)}
                value={item.label ?? ""}
                maxLength={160}
                placeholder={t("备注说明（选填）", "Label / note (optional)")}
                onChange={(e) => patchItem({ label: e.target.value })}
              />
            </div>
            {kind === "webpage" && probeResult && (
              <p
                className={
                  probeResult.ok
                    ? "text-emerald-700 text-xs dark:text-emerald-300"
                    : "text-amber-700 text-xs dark:text-amber-300"
                }
              >
                {probeResult.ok
                  ? t(
                      `可达性正常（HTTP ${probeResult.http_status ?? 200}）`,
                      `Reachable (HTTP ${probeResult.http_status ?? 200})`,
                    )
                  : (probeResult.warning ?? t("访问异常，建议改用领域工具或仅参考", "Unreachable warning"))}
              </p>
            )}
          </div>
        );
      })}
      {probeError && (
        <p role="alert" className="text-destructive text-xs">
          {probeError}
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => set([...items, { kind: "tool", tool: "", required: true }])}
        >
          <Plus />
          {t("添加工具来源", "Add tool source")}
        </Button>
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => set([...items, { kind: "webpage", url: "", required: true }])}
        >
          <Plus />
          {t("添加网页来源", "Add webpage source")}
        </Button>
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => set([...items, { kind: "reference", url: "", label: "", required: false }])}
        >
          <Plus />
          {t("添加参考说明", "Add reference")}
        </Button>
      </div>
    </fieldset>
  );
}

export function ResearchCreator({
  project,
  onCreated,
  onCancel,
}: {
  project: string;
  onCreated: (id: number) => void;
  onCancel: () => void;
}) {
  const zh = useLocale().locale === "zh";
  const t = (cn: string, en: string) => (zh ? cn : en);
  const [branch, setBranch] = useState<Branch>("choose");
  const [prompt, setPrompt] = useState("");
  const [draft, setDraft] = useState<Brief>(() => emptyBrief());
  const [preview, setPreview] = useState(false);
  const [early, setEarly] = useState(false);
  const [paused, setPaused] = useState(false);
  const [deps, setDeps] = useState<Selected[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const requestKey = useRef("");
  const heading = useRef<HTMLHeadingElement>(null);
  const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  const brief = normalizeBrief(draft);
  const issue = briefError(brief, zh);
  const cadence = draft.weekly ?? draft.interval ?? null;
  const focus = () => queueMicrotask(() => heading.current?.focus());

  function update(patch: Partial<Brief>) {
    requestKey.current = "";
    setDraft((prev) => ({ ...prev, ...patch }));
  }

  async function openPlannerConversation() {
    const message = prompt.trim();
    if (!message || busy) return;
    setBusy(true);
    setError("");
    try {
      const conv = await createConversation({ project_id: Number(project), agent_key: "research_planner" });
      await sendConversationMessage(conv.id, message);
      window.location.assign(`/chat/?project=${encodeURIComponent(project)}&conversation=${conv.id}`);
    } catch {
      setError(
        t(
          "无法启动研究规划助手对话，请稍后重试或改用直接填写配置。",
          "Could not start the research planning conversation. Try again or configure manually.",
        ),
      );
      setBusy(false);
    }
  }

  async function create() {
    if (issue || busy) return;
    setBusy(true);
    setError("");
    if (!requestKey.current) requestKey.current = newIdempotencyKey();
    try {
      const payload = {
        brief,
        dependencies: choices(deps),
        auto_start: !paused,
        ...(cadence ? { draft_timezone: timezone, enable_when_ready: early } : {}),
      };
      const result = await runtimeFetch<{ series: { id: number } }>(`/api/v1/projects/${project}/research`, {
        method: "POST",
        headers: { "Content-Type": "application/json", "Idempotency-Key": requestKey.current },
        body: JSON.stringify(payload),
      });
      onCreated(result.series.id);
    } catch (e) {
      if (e instanceof RuntimeAPIError && e.status === 409) {
        requestKey.current = "";
        setError(t("配置已变化，请核对后再创建。", "Please review the settings and try again."));
      } else {
        setError(dependencyError(e, zh) || t("未能创建连续研究，请稍后重试。", "Could not create research series."));
      }
    } finally {
      setBusy(false);
    }
  }

  const selectClass = "h-9 w-full rounded-md border bg-background px-2 text-sm";

  return (
    <section
      className="space-y-5 rounded-xl border border-primary/15 bg-card/90 p-5 text-sm shadow-xs sm:p-6"
      aria-labelledby="new-research-title"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2.5">
          {branch !== "choose" && !preview && (
            <BackButton
              onClick={() => {
                setBranch("choose");
                setError("");
              }}
            >
              {t("返回", "Back")}
            </BackButton>
          )}
          <h2 id="new-research-title" className="font-semibold text-base sm:text-lg">
            {t("新建连续研究（通用模式）", "New continuous research (Universal)")}
          </h2>
        </div>
        <Button variant="ghost" size="sm" disabled={busy} onClick={onCancel}>
          {t("取消", "Cancel")}
        </Button>
      </div>

      {branch === "choose" && !preview && (
        <div className="grid gap-4 md:grid-cols-2">
          <button
            type="button"
            className="flex flex-col items-start gap-2 rounded-xl border bg-background/80 p-4 text-left transition-colors hover:border-primary/40 hover:bg-muted/40"
            onClick={() => {
              setBranch("planner");
              setError("");
            }}
          >
            <div className="flex items-center gap-2 font-semibold">
              <MessageSquare className="size-4 text-primary" />
              {t("通过研究规划助手对话创建", "Plan with @research_planner")}
            </div>
            <p className="text-muted-foreground text-xs leading-relaxed">
              {t(
                "用自然语言描述你想周期性研究什么、每期希望交付哪些信息。助手会先查看当前领域资料、工具与已有任务，与你确认目标和交付规范后创建。",
                "Describe what to research periodically and what each period should deliver. The planner inspects your domain first and confirms the plan before creating.",
              )}
            </p>
          </button>

          <button
            type="button"
            className="flex flex-col items-start gap-2 rounded-xl border bg-background/80 p-4 text-left transition-colors hover:border-primary/40 hover:bg-muted/40"
            onClick={() => {
              setBranch("form");
              setError("");
              focus();
            }}
          >
            <div className="flex items-center gap-2 font-semibold">
              <PencilLine className="size-4 text-primary" />
              {t("直接填写通用配置", "Configure manually")}
            </div>
            <p className="text-muted-foreground text-xs leading-relaxed">
              {t(
                "不限制固定模板或指标表格。直接填写研究目标、每期交付内容、方法与约束、信息源和运行周期。",
                "No rigid templates or metric grids. Define your objective, deliverables, methodology, sources, and schedule directly.",
              )}
            </p>
          </button>
        </div>
      )}

      {branch === "planner" && !preview && (
        <div className="space-y-3">
          <p className="text-muted-foreground text-xs">
            {t(
              "描述研究目标、期望每期交付的内容与格式、数据来源和运行频率。点击后将打开 @research_planner 对话，在确认前不会直接创建任务。",
              "Describe the objective, expected deliverables, sources and cadence. Opens a @research_planner conversation without creating anything until you confirm.",
            )}
          </p>
          <Textarea
            rows={5}
            maxLength={4000}
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
            placeholder={t(
              "例如：每 6 小时扫描一次 Polymarket 和 Kalshi 平台上存在对冲套利的盘口组合。每次执行完告诉我可对冲的盘口组合、盘口介绍、YES/NO 描述、两个平台的链接、价格、手续费、净利润和风险说明。",
              "e.g. Every 6 hours scan Polymarket and Kalshi for hedge/arbitrage market pairs. Deliver each pair with intro, YES/NO descriptions, both platform URLs, prices, fees, net profit, and risks.",
            )}
          />
          <div className="flex justify-end gap-2">
            <Button disabled={!prompt.trim() || busy} onClick={() => void openPlannerConversation()}>
              {busy ? <LoaderCircle className="animate-spin" /> : <MessageSquare />}
              {t("打开规划对话", "Start planning chat")}
            </Button>
          </div>
        </div>
      )}

      {branch === "form" && !preview && (
        <div className="space-y-4">
          <h3 tabIndex={-1} ref={heading} className="font-semibold outline-none">
            {t("定义研究目标与交付规范", "Define objective & deliverables")}
          </h3>

          <label className="block space-y-1.5" htmlFor="research-title">
            <span className="font-medium">{t("研究主题", "Title")}</span>
            <Input
              id="research-title"
              maxLength={160}
              value={draft.title}
              onChange={(e) => update({ title: e.target.value })}
              placeholder={t("例如：Polymarket × Kalshi 对冲套利巡检", "e.g. Polymarket × Kalshi Hedge Scanner")}
            />
          </label>

          <label className="block space-y-1.5" htmlFor="research-objective">
            <span className="font-medium">{t("研究目标", "Objective")}</span>
            <Textarea
              id="research-objective"
              rows={3}
              maxLength={2000}
              value={draft.objective}
              onChange={(e) => update({ objective: e.target.value })}
              placeholder={t(
                "每期需要回答或发现的核心问题，例如：找出 Polymarket 和 Kalshi 平台上存在对冲套利空间的活跃盘口组合。",
                "Core question or discovery goal for each period.",
              )}
            />
          </label>

          <label className="block space-y-1.5" htmlFor="research-deliverable">
            <span className="font-medium">{t("每期交付要求（选填）", "Deliverable specification (optional)")}</span>
            <Textarea
              id="research-deliverable"
              rows={4}
              maxLength={4000}
              value={draft.deliverable_spec}
              onChange={(e) => update({ deliverable_spec: e.target.value })}
              placeholder={t(
                "说明每期报告和结构化 records 数组应包含哪些内容，例如：每组可对冲盘口需包含盘口介绍、YES/NO 规则描述、双平台可点击链接、买入方向、价格、手续费、净利润、容量和风险提示。",
                "Specify what each period's Markdown report and optional structured records should contain.",
              )}
            />
          </label>

          <label className="block space-y-1.5" htmlFor="research-methodology">
            <span className="font-medium">{t("方法与约束（选填）", "Methodology & constraints (optional)")}</span>
            <Textarea
              id="research-methodology"
              rows={4}
              maxLength={8000}
              value={draft.methodology}
              onChange={(e) => update({ methodology: e.target.value })}
              placeholder={t(
                "例如：仅使用只读行情/订单簿工具；禁止交易写操作；剔除政治与体育类目；到期前 30 分钟内不出建仓建议。",
                "Collection rules, filters, risk guardrails, verification requirements.",
              )}
            />
          </label>

          <SourceRows
            project={project}
            zh={zh}
            items={
              draft.source_items ?? draft.sources.map((url) => ({ kind: "webpage" as const, url, required: true }))
            }
            set={(source_items) => update({ sources: [], source_items })}
          />

          <div className="grid gap-4 sm:grid-cols-3">
            <label className="space-y-1.5" htmlFor="research-continuity">
              <span className="font-medium">{t("跨期延续模式", "Continuity mode")}</span>
              <select
                id="research-continuity"
                className={selectClass}
                value={draft.continuity_mode ?? "carryover"}
                onChange={(e) => update({ continuity_mode: e.target.value as ContinuityMode })}
              >
                <option value="carryover">{t("延续上期上下文（推荐）", "Carryover context (default)")}</option>
                <option value="independent">{t("每期独立执行", "Independent periods")}</option>
              </select>
            </label>

            <label className="space-y-1.5" htmlFor="research-advancement">
              <span className="font-medium">{t("推进策略", "Advancement mode")}</span>
              <select
                id="research-advancement"
                className={selectClass}
                value={draft.advancement_mode ?? "auto"}
                onChange={(e) => update({ advancement_mode: e.target.value as AdvancementMode })}
              >
                <option value="auto">{t("自动推进（校验通过即生效）", "Auto-advance (default)")}</option>
                <option value="manual">{t("人工确认基线", "Manual baseline gate")}</option>
              </select>
            </label>

            <label className="space-y-1.5" htmlFor="research-record-key">
              <span className="font-medium">{t("结构化去重键（选填）", "Record key (optional)")}</span>
              <Input
                id="research-record-key"
                maxLength={64}
                value={draft.record_key ?? ""}
                onChange={(e) => update({ record_key: e.target.value })}
                placeholder={t("例如 pair_key", "e.g. pair_key")}
              />
            </label>
          </div>
          <p className="text-muted-foreground text-xs">
            {t(
              "仅当你希望自动对比每期 JSON records 数组的新增/变化/移除时，才需要填写去重键（如 pair_key）。纯 Markdown 报告可留空。",
              "Set a record key only when you want automated collection diffs across periods. Leave blank for pure Markdown reports.",
            )}
          </p>

          <label className="flex cursor-pointer items-start gap-3 rounded-lg border border-amber-300/70 bg-amber-50/60 p-3 text-sm dark:border-amber-500/30 dark:bg-amber-500/10">
            <input
              type="checkbox"
              className="mt-1 size-4 accent-amber-600"
              checked={Boolean(draft.turbo_mode)}
              disabled={busy}
              onChange={(e) => update({ turbo_mode: e.target.checked })}
            />
            <span className="space-y-1">
              <span className="flex items-center gap-1.5 font-medium text-amber-950 dark:text-amber-100">
                <Zap className="size-4 text-amber-600 dark:text-amber-400" />
                {t("Turbo 模式（自主交易 / 套利）", "Turbo mode (autonomous trading)")}
              </span>
              <span className="block text-muted-foreground text-xs leading-relaxed">
                {t(
                  "开启后，在已勾选对应工具权限的前提下，不限制模型使用 Tether WDK、Polymarket、Kalshi 的交易能力，后续期次与定时计划将自动继承该设置；硬安全红线仍生效，所有操作全量审计。",
                  "When enabled, authorized Tether WDK, Polymarket, and Kalshi trading capabilities run autonomously without per-trade approval (only for tools already enabled in role settings). Inherited by future periods and scheduled runs. Hard deny rules stay active and all actions are audited.",
                )}
              </span>
            </span>
          </label>

          <DependencyPicker project={project} value={deps} onChange={setDeps} research disabled={busy} />

          <CadenceFields
            optional
            value={cadence}
            onChange={(v) => update({ weekly: v && "weekday" in v ? v : null, interval: v && "unit" in v ? v : null })}
          />
          {cadence && (
            <p className="text-muted-foreground text-xs">
              {t(
                "按当前时区保存。自动推进模式下，第一期校验通过并完成后即可自动开启后续定时执行。",
                "Saved in current timezone. In auto-advance mode, recurring runs activate once period 1 validates and completes.",
              )}{" "}
              · {timezone}
            </p>
          )}

          <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-4">
            <p aria-live="polite" className="text-muted-foreground text-xs">
              {issue ||
                t(
                  "通用模式无固定指标表限制，每期直接交付完整报告与可选结构化记录。",
                  "Universal mode imposes no rigid metric table.",
                )}
            </p>
            <Button
              disabled={busy || !!issue}
              onClick={() => {
                setEarly(draft.advancement_mode !== "manual");
                setPreview(true);
                setError("");
                focus();
              }}
            >
              <ClipboardList />
              {t("预览研究配置", "Preview config")}
            </Button>
          </div>
        </div>
      )}

      {preview && (
        <div className="space-y-4">
          <h3 ref={heading} tabIndex={-1} className="font-semibold text-lg outline-none">
            {brief.title}
          </h3>
          <dl className="grid gap-3 rounded-lg bg-muted/60 p-4 sm:grid-cols-[auto_1fr]">
            {(
              [
                [t("研究目标", "Objective"), [brief.objective]],
                [t("交付要求", "Deliverables"), brief.deliverable_spec ? [brief.deliverable_spec] : []],
                [t("方法与约束", "Methodology"), brief.methodology ? [brief.methodology] : []],
                [
                  t("延续与推进", "Modes"),
                  [
                    `${continuityModeLabel(brief.continuity_mode, zh)} · ${advancementModeLabel(brief.advancement_mode, zh)}` +
                      (brief.record_key ? ` · ${t("去重键", "Key")}: ${brief.record_key}` : ""),
                  ],
                ],
                [
                  t("Turbo 模式", "Turbo mode"),
                  [
                    brief.turbo_mode
                      ? t("已开启（后续期次自动继承）", "Enabled (inherited by future periods)")
                      : t("未开启", "Off"),
                  ],
                ],
                [
                  t("信息来源", "Sources"),
                  brief.source_items?.length
                    ? brief.source_items.map((item) => {
                        const kind = effectiveSourceKind(item);
                        const target = item.tool || item.url || item.label || "";
                        const reqText = item.required ? t("必查", "required") : t("可选/仅参考", "optional/reference");
                        return `[${sourceKindLabel(kind, zh)} · ${reqText}] ${target}${item.label && item.label !== target ? ` (${item.label})` : ""}`;
                      })
                    : brief.sources,
                ],
                [
                  t("执行周期", "Frequency"),
                  cadence
                    ? [
                        cadenceLabel(cadence, zh) +
                          " · " +
                          timezone +
                          (early ? t("（创建时启用）", " (enabled)") : t("（暂不启用）", " (disabled)")),
                      ]
                    : [t("仅本期", "This period only")],
                ],
              ] as const
            ).map(([name, values]) => (
              <div key={String(name)} className="contents">
                <dt className="text-muted-foreground">{name}</dt>
                <dd className="min-w-0 whitespace-pre-wrap break-words">{values.join("\n") || t("未指定", "None")}</dd>
              </div>
            ))}
          </dl>

          {cadence && (
            <div className="space-y-1 rounded-lg border p-3">
              <label className="flex items-center gap-2">
                <input
                  name="early"
                  type="checkbox"
                  checked={early}
                  disabled={busy}
                  onChange={(e) => setEarly(e.target.checked)}
                />
                {t("启用周期计划", "Enable recurring schedule")}
              </label>
              <p className="text-muted-foreground text-xs">
                {early
                  ? t(
                      brief.advancement_mode === "manual"
                        ? "人工确认基线模式下，需确认第一期基线后才会开始定时执行。"
                        : "自动推进模式下，第一期校验通过并完成后自动开始后续定时执行（每期默认 80 次调用、50 万 Token、60 分钟）。",
                      brief.advancement_mode === "manual"
                        ? "In manual mode, scheduled runs start after you confirm the first baseline."
                        : "In auto-advance mode, recurring runs start automatically once period 1 validates and completes.",
                    )
                  : t("默认保存为停用草稿，创建后可随时启用。", "Saved disabled by default. Enable anytime later.")}
              </p>
            </div>
          )}

          <label className="flex items-center gap-2">
            <input type="checkbox" checked={paused} disabled={busy} onChange={(e) => setPaused(e.target.checked)} />
            {t("仅创建，稍后在任务页启动", "Create paused and start later from Tasks")}
          </label>

          <div className="flex flex-wrap justify-between gap-2">
            <Button
              variant="outline"
              disabled={busy}
              onClick={() => {
                setPreview(false);
                setError("");
                focus();
              }}
            >
              <ArrowLeft />
              {t("返回修改", "Back to edit")}
            </Button>
            <Button disabled={busy || !!issue} onClick={() => void create()}>
              <Check />
              {paused ? t("确认创建", "Confirm creation") : t("确认并开始第一期", "Confirm and start")}
            </Button>
          </div>
        </div>
      )}

      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
    </section>
  );
}
