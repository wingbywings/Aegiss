"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import Link from "next/link";

import { Bell, CalendarClock, History } from "lucide-react";

import { ListPager, ModuleBlock, ModuleCard, usePagedItems } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import { type Cadence, cadenceLabel, type Interval } from "@/lib/research-brief";
import { runtimeFetch, runtimeMutate } from "@/lib/runtime-api";
import { decimalAmount, toMicros, usdt } from "@/lib/usdt";

import { CadenceFields } from "./cadence";

type Limits = { calls: number; tokens: number; micros: number; workers: number; minutes: number; concurrent: number };
type Plan = {
  id: number;
  revision: number;
  series_id: number;
  enabled: boolean;
  waiting_for_baseline: boolean;
  preview: string[];
  config: {
    interval?: Interval;
    schedule: { at: string; weekdays?: number[]; timezone: string; misfire: string; window_minutes: number };
    instructions: string;
    baseline: string;
    version?: number;
    approval: string;
    limits: Limits;
  };
};
function frequency(p: Plan): Cadence {
  return p.config.interval ?? { weekday: p.config.schedule.weekdays?.[0] ?? 1, at: p.config.schedule.at };
}
type Notice = {
  id: number;
  plan_id: number;
  series_id: number;
  category: string;
  detail: string;
  read_at?: string;
  created_at: string;
  exploration_id?: number;
  version_id?: number;
  source_version_id?: number;
};
type Fire = {
  id: number;
  plan_id: number;
  plan_revision: number;
  exploration_id?: number;
  state: string;
  reason: string;
  task_status?: string;
  slot?: string;
  created_at: string;
  calls: number;
  tokens: number;
  cost_micros?: number | null;
  estimated: number;
  limits: Limits;
  source_version_id?: number;
};
type Dashboard = { plans: Plan[]; fires: Fire[]; inbox: Notice[]; unread: number };
const terms: Record<string, [string, string]> = {
  dependency_import_failed: ["依赖导入失败，已跳过本期", "Import failed, period skipped"],
  dependency_unavailable: ["依赖版本不可用，已跳过本期", "Dependency unavailable, period skipped"],
  trial: ["手动试跑", "Trial"],
  scheduled: ["按时启动", "On schedule"],
  deferred: ["等待后启动", "Deferred start"],
  catch_up: ["补跑最近一期", "Latest missed slot"],
  window_closed: ["错过执行窗口", "Window closed"],
  newer_slot: ["合并至更新时隙", "Merged into a newer slot"],
  plan_edited: ["计划已调整", "Schedule changed"],
  plan_paused: ["计划暂停", "Plan paused"],
  restored: ["恢复后停用", "Paused after restore"],
  prior_active: ["上期仍在执行或暂停中", "Previous task active or paused"],
  project_limit: ["已达领域并发上限", "Domain at capacity"],
  waiting: ["等待", "Waiting"],
  started: ["已创建任务", "Task created"],
  skipped: ["已跳过", "Skipped"],
  merged: ["已合并", "Merged"],
  approval: ["待审批", "Approval"],
  missing: ["待补资料", "Missing evidence"],
  budget: ["预算与限额", "Budget"],
  change: ["重要变化", "Changes"],
  summary: ["无变化汇总", "No changes"],
  calls: ["调用次数已达上限", "Call limit reached"],
  tokens: ["Token 额度不足", "Insufficient tokens"],
  cost: ["金额额度不足", "Cost limit reached"],
  deadline: ["已达时限", "Time limit reached"],
  tool_approval: ["有工具等待授权", "A tool needs approval"],
  source_unavailable: ["基线已撤回或不可用，请重新选择", "Select an available confirmed baseline"],
  evidence_incomplete: ["本期缺少有效证据，请核实", "Review missing evidence"],
  review_changes: ["检测到变化，请比较两期成果", "Review changes between versions"],
  price_unknown: ["模型缺少定价，请配置后恢复任务", "Set model pricing before resuming"],
  no_change: ["本期已核查，未发现变化", "Checked, no changes detected"],
  paused: ["已暂停", "Paused"],
  open: ["运行中", "Running"],
  achieved: ["已完成", "Completed"],
  cancelled: ["已终止", "Cancelled"],
  failed: ["失败", "Failed"],
};

function formatPlanSlot(slot: string, timezone: string, isHours: boolean, zh: boolean) {
  return new Date(slot).toLocaleString(zh ? "zh-CN" : "en-GB", {
    timeZone: timezone,
    year: "numeric",
    timeZoneName: isHours ? "shortOffset" : undefined,
    month: "short",
    day: "numeric",
    weekday: "short",
    hour: "2-digit",
    minute: "2-digit",
  });
}

const FIRE_STATE_BADGE: Record<string, string> = {
  started:
    "border-emerald-300/80 bg-emerald-100/80 text-emerald-800 dark:border-emerald-400/35 dark:bg-emerald-500/20 dark:text-emerald-200",
  waiting:
    "border-amber-300/80 bg-amber-100/80 text-amber-900 dark:border-amber-400/35 dark:bg-amber-500/20 dark:text-amber-200",
  skipped: "border-border/70 bg-muted/60 text-muted-foreground dark:bg-muted/30",
  merged: "border-sky-300/80 bg-sky-100/80 text-sky-800 dark:border-sky-400/35 dark:bg-sky-500/20 dark:text-sky-200",
};

export function ResearchScheduleStatus({
  project,
  series,
  baseline,
  suggested,
  scheduleHref,
}: {
  project: string;
  series: number;
  baseline?: number;
  suggested?: Cadence;
  scheduleHref: string;
}) {
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const label = (v: string) => terms[v]?.[zh ? 0 : 1] ?? v;
  const path = `/api/v1/projects/${project}/research-plans?before=0`;
  const [data, setData] = useState<Dashboard>();
  const [error, setError] = useState("");
  useEffect(() => {
    let active = true;
    const load = () => {
      void runtimeFetch<Dashboard>(path)
        .then((d) => {
          if (active) {
            setData(d);
            setError("");
          }
        })
        .catch(() => {
          if (active) setError(zh ? "读取周期执行情况失败" : "Could not load schedule status");
        });
    };
    load();
    const timer = setInterval(() => {
      if (!document.hidden) load();
    }, 30000);
    return () => {
      active = false;
      clearInterval(timer);
    };
  }, [path, zh]);

  const action = (
    <Button asChild size="sm" variant="outline">
      <Link href={scheduleHref}>{t("管理周期研究计划", "Manage schedule")}</Link>
    </Button>
  );

  if (!data) {
    return (
      <ModuleCard tone="teal" title={t("周期执行情况", "Recurring execution status")} actions={action}>
        {error ? (
          <p role="alert" className="text-destructive text-xs">
            {error}
          </p>
        ) : (
          <p role="status" className="text-muted-foreground text-xs">
            {t("正在读取周期执行情况…", "Loading schedule status…")}
          </p>
        )}
      </ModuleCard>
    );
  }

  const seriesPlans = (data.plans ?? []).filter((p) => p.series_id === series);
  const planIds = new Set(seriesPlans.map((p) => p.id));
  const seriesFires = (data.fires ?? []).filter((f) => planIds.has(f.plan_id));
  const seriesUnread = (data.inbox ?? []).filter((n) => n.series_id === series && !n.read_at);

  const waitingPlans = seriesPlans.filter((p) => p.waiting_for_baseline);
  const enabledPlans = seriesPlans.filter((p) => p.enabled && !p.waiting_for_baseline);
  const disabledPlans = seriesPlans.filter((p) => !p.enabled && !p.waiting_for_baseline);

  const nextCandidate = enabledPlans
    .map((p) => (p.preview[0] ? { plan: p, slot: p.preview[0], ms: new Date(p.preview[0]).getTime() } : null))
    .filter((item): item is { plan: Plan; slot: string; ms: number } => item !== null && !Number.isNaN(item.ms))
    .sort((a, b) => a.ms - b.ms)[0];

  const planSummaryParts: string[] = [];
  if (enabledPlans.length > 0)
    planSummaryParts.push(t(`已启用 ${enabledPlans.length}`, `${enabledPlans.length} enabled`));
  if (waitingPlans.length > 0)
    planSummaryParts.push(t(`等待基准 ${waitingPlans.length}`, `${waitingPlans.length} waiting baseline`));
  if (disabledPlans.length > 0)
    planSummaryParts.push(t(`未启用 ${disabledPlans.length}`, `${disabledPlans.length} disabled`));

  return (
    <ModuleCard tone="teal" title={t("周期执行情况", "Recurring execution status")} actions={action}>
      {error && (
        <p role="alert" className="text-destructive text-xs">
          {error}
        </p>
      )}
      <div className="grid gap-3 text-sm sm:grid-cols-3">
        <ModuleBlock title={t("计划状态", "Plan status")}>
          {seriesPlans.length === 0 ? (
            <div className="space-y-1">
              <p className="font-medium">{t("未配置", "Not configured")}</p>
              {suggested && (
                <p className="text-muted-foreground text-xs">
                  {t("建议", "Suggested")}：{cadenceLabel(suggested, zh)}
                </p>
              )}
            </div>
          ) : (
            <p className="font-medium">{planSummaryParts.join(" · ")}</p>
          )}
        </ModuleBlock>
        <ModuleBlock title={t("下次计划执行", "Next scheduled run")}>
          {nextCandidate ? (
            <p className="font-medium">
              {formatPlanSlot(
                nextCandidate.slot,
                nextCandidate.plan.config.schedule.timezone,
                nextCandidate.plan.config.interval?.unit === "hours",
                zh,
              )}
            </p>
          ) : waitingPlans.length > 0 ? (
            <p className="font-medium text-amber-700 dark:text-amber-300">
              {t("等待确认对比基准", "Waiting for baseline confirmation")}
            </p>
          ) : seriesPlans.length > 0 ? (
            <p className="text-muted-foreground">{t("未启用定时触发", "No active schedule")}</p>
          ) : (
            <p className="text-muted-foreground">—</p>
          )}
        </ModuleBlock>
        <ModuleBlock title={t("触发与提醒", "Runs & alerts")}>
          <p className="font-medium">
            {t(`共 ${seriesFires.length} 次触发`, `${seriesFires.length} runs`)} ·{" "}
            {seriesUnread.length > 0
              ? t(`${seriesUnread.length} 条未读提醒`, `${seriesUnread.length} unread`)
              : t("无未读提醒", "No unread alerts")}
          </p>
        </ModuleBlock>
      </div>
      {seriesPlans.length > 0 && (
        <ul className="space-y-2 text-xs">
          {seriesPlans.map((p) => (
            <li
              key={p.id}
              className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-background/70 bg-background/75 p-3 dark:border-white/10 dark:bg-background/40"
            >
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <span className="font-medium">
                  #{p.id} · R{p.revision}
                </span>
                <Badge
                  variant="outline"
                  className={
                    p.waiting_for_baseline
                      ? "border-amber-300/80 bg-amber-100/80 text-amber-900 dark:border-amber-400/35 dark:bg-amber-500/20 dark:text-amber-200"
                      : p.enabled
                        ? "border-emerald-300/80 bg-emerald-100/80 text-emerald-800 dark:border-emerald-400/35 dark:bg-emerald-500/20 dark:text-emerald-200"
                        : "border-border/70 bg-muted/60 text-muted-foreground dark:bg-muted/30"
                  }
                >
                  {p.waiting_for_baseline
                    ? t("等待对比基准", "Waiting for baseline")
                    : p.enabled
                      ? t("已启用", "Enabled")
                      : t("未启用", "Disabled")}
                </Badge>
                <span className="text-muted-foreground">
                  {cadenceLabel(frequency(p), zh)} · {p.config.schedule.timezone} ·{" "}
                  {p.config.version ? `V${p.config.version}` : t("最新确认版", "Latest confirmed")}
                </span>
              </div>
              <span className="text-muted-foreground">
                {p.waiting_for_baseline
                  ? t("确认基准后自动开始调度", "Starts automatically after baseline")
                  : p.enabled && p.preview[0]
                    ? `${t("下次", "Next")}: ${formatPlanSlot(
                        p.preview[0],
                        p.config.schedule.timezone,
                        p.config.interval?.unit === "hours",
                        zh,
                      )}`
                    : !baseline
                      ? t("尚未确认对比基准", "No baseline yet")
                      : t("已暂停定时触发", "Paused")}
              </span>
            </li>
          ))}
        </ul>
      )}
      <ModuleBlock title={t("近期周期触发", "Recent scheduled runs")}>
        {seriesFires.length === 0 ? (
          <p className="text-muted-foreground text-xs">{t("尚无周期触发记录", "No scheduled runs yet")}</p>
        ) : (
          <ul className="space-y-2 text-xs">
            {seriesFires.slice(0, 5).map((f) => (
              <li
                key={f.id}
                className="flex flex-wrap items-center justify-between gap-2 border-border/60 border-b pb-2 last:border-b-0 last:pb-0"
              >
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                  <span className="text-muted-foreground tabular-nums">
                    {new Date(f.slot ?? f.created_at).toLocaleString(zh ? "zh-CN" : "en-GB")}
                  </span>
                  <span className="font-mono text-muted-foreground">#{f.plan_id}</span>
                  <Badge variant="outline" className={FIRE_STATE_BADGE[f.state] ?? FIRE_STATE_BADGE.skipped}>
                    {label(f.state)}
                  </Badge>
                  <span>{label(f.reason)}</span>
                </div>
                {f.exploration_id && (
                  <div className="flex flex-wrap items-center gap-2 text-muted-foreground">
                    <Link
                      className="font-medium text-foreground underline"
                      href={`/tasks/?project=${project}&id=${f.exploration_id}`}
                    >
                      {t("任务", "Task")} #{f.exploration_id}
                    </Link>
                    {f.task_status && <span>· {label(f.task_status)}</span>}
                    <span>
                      · {f.limits.calls > 0 ? `${f.calls}/${f.limits.calls}` : f.calls} {t("次调用", "calls")}
                    </span>
                    <span>· {f.limits.tokens > 0 ? `${f.tokens}/${f.limits.tokens}` : f.tokens} tokens</span>
                  </div>
                )}
              </li>
            ))}
          </ul>
        )}
      </ModuleBlock>
    </ModuleCard>
  );
}

export function ResearchAutomation({
  project,
  series,
  baseline,
  suggested,
  confirmed,
  onChanged,
}: {
  project: string;
  series?: number;
  baseline?: number;
  suggested?: Cadence;
  confirmed: { id: number; label: string }[];
  onChanged?: () => void | Promise<void>;
}) {
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const label = (v: string) => terms[v]?.[zh ? 0 : 1] ?? v;
  const base = `/api/v1/projects/${project}`;
  const path = `${base}/research-plans`;
  const [data, setData] = useState<Dashboard>();
  const [cadence, setCadence] = useState<Cadence>(suggested ?? { weekday: 1, at: "09:00" });
  const formTop = useRef<HTMLFormElement>(null);
  const [edit, setEdit] = useState<Plan>();
  const [form, setForm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [filter, setFilter] = useState("");
  const [cursor, setCursor] = useState(0);
  const refresh = useCallback(async () => {
    const d = await runtimeFetch<Dashboard>(`${path}?before=${cursor}`);
    setData(d);
  }, [path, cursor]);
  useEffect(() => {
    const update = () => void refresh().catch(() => setError(zh ? "读取计划失败" : "Could not load schedules"));
    update();
    const timer = setInterval(update, 30000);
    return () => clearInterval(timer);
  }, [refresh, zh]);
  const visibleInbox = (data?.inbox ?? []).filter((n) => (filter ? n.category === filter : n.category !== "summary"));
  const pagedInbox = usePagedItems(visibleInbox, `${filter}|${cursor}|${visibleInbox.length}`);
  const pagedFires = usePagedItems(data?.fires ?? [], `${data?.fires.length ?? 0}|${cursor}`);
  const seriesPlans = (data?.plans ?? []).filter((p) => p.series_id === series);
  const pagedPlans = usePagedItems(seriesPlans, `${series ?? 0}|${seriesPlans.length}`);
  if (!data) {
    return error ? (
      <p role="alert" className="text-destructive">
        {error}
      </p>
    ) : (
      <p role="status" className="text-muted-foreground text-sm">
        {t("正在读取周期计划…", "Loading schedules…")}
      </p>
    );
  }
  const plans = seriesPlans;
  const c = edit?.config;
  const field = "h-9 w-full rounded-md border bg-background px-2";
  async function change(fn: () => Promise<string>) {
    if (busy) return;
    setBusy(true);
    setError("");
    setMessage("");
    try {
      setMessage(await fn());
      await refresh();
      await onChanged?.();
    } catch {
      setError(
        t(
          "操作失败，请检查参数、基线和计划修订后重试。",
          "Check the settings, baseline and plan revision before retrying.",
        ),
      );
    } finally {
      setBusy(false);
    }
  }
  function action(plan: Plan, name: string) {
    void change(async () => {
      const result = await runtimeMutate<Fire | Plan>(`${path}/${plan.id}/${name}`, { revision: plan.revision });
      if ("state" in result) return `${label(result.state)} · ${label(result.reason)}`;
      if (result.waiting_for_baseline)
        return t("已提前启用。确认对比基准后自动开始计时。", "Enabled. Timing starts when you confirm the baseline.");
      return result.enabled
        ? t("已启用周期计划", "Schedule enabled")
        : t("已暂停后续触发，在途任务不受影响。", "Future slots paused. Active tasks continue.");
    });
  }
  function save(fd: FormData) {
    let budget: number;
    try {
      budget = toMicros(String(fd.get("micros")));
    } catch {
      setError(t("请填写 USDT 金额，最多 6 位小数。", "Enter a USDT amount with up to six decimals."));
      return;
    }
    const num = (key: string) => Number(fd.get(key));
    const baselineMode = String(fd.get("baseline") ?? "latest");
    const fixed = baselineMode === "fixed";
    const config = {
      template: "general_v1",
      baseline: baselineMode,
      version: fixed ? Number(fd.get("version")) : 0,
      approval: fd.get("approval"),
      instructions: fd.get("instructions"),
      interval: "unit" in cadence ? cadence : undefined,
      schedule: {
        at: "weekday" in cadence ? cadence.at : "",
        weekdays: "weekday" in cadence ? [cadence.weekday] : [],
        timezone: String(fd.get("timezone")).trim(),
        window_minutes: num("window"),
        misfire: fd.get("misfire"),
      },
      limits: {
        calls: num("calls"),
        tokens: num("tokens"),
        micros: budget,
        workers: num("workers"),
        concurrent: num("concurrent"),
        minutes: num("minutes"),
      },
    };
    void change(async () => {
      const saved = await runtimeMutate<Plan>(path, {
        id: edit?.id,
        enabled: edit?.enabled,
        revision: edit?.revision,
        series_id: series,
        config,
      });
      setForm(false);
      setEdit(undefined);
      if (saved.waiting_for_baseline)
        return t("周期已更新，仍在等待对比基准。", "Schedule updated. Still waiting for a baseline.");
      if (edit?.enabled)
        return t("周期已更新，计划保持启用，在途任务不受影响。", "Schedule updated. Active tasks continue.");
      return t(
        "已保存为停用草稿，请核对未来三次时间后启用。",
        "Saved disabled. Check the next three runs before enabling.",
      );
    });
  }
  return (
    <section
      id="research-schedule"
      className="space-y-4 rounded-xl border border-indigo-200/80 bg-indigo-50/80 p-4 text-sm shadow-xs sm:p-5 dark:border-indigo-400/25 dark:bg-indigo-500/10"
    >
      <div className="flex flex-wrap items-center gap-2">
        <CalendarClock className="size-4" />
        <h2 className="font-semibold">{t("周期研究计划", "Recurring research")}</h2>
        <Button
          size="sm"
          variant="outline"
          className="ml-auto"
          disabled={busy}
          onClick={() => {
            setEdit(undefined);
            setCadence(suggested ?? { weekday: 1, at: "09:00" });
            setForm(true);
          }}
        >
          {t("新建计划", "New schedule")}
        </Button>
      </div>
      {suggested && plans.length === 0 && (
        <p className="text-muted-foreground text-xs">
          {t("第一期建议周期", "Suggested frequency")} · {cadenceLabel(suggested, zh)} · {t("尚未启用", "Inactive")}
        </p>
      )}
      {!baseline && (
        <p className="text-muted-foreground">
          {t(
            "可以提前启用。确认对比基准后才会开始计时，也才能立即执行。等待期间不会补跑或产生周期任务费用。",
            "You can enable the schedule now. Timing and manual runs require a confirmed baseline. No catch-up or scheduled charges while waiting.",
          )}
        </p>
      )}
      {message && <p role="status">{message}</p>}
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
      {form && (
        <form
          ref={formTop}
          key={edit?.id ?? 0}
          className="space-y-3 rounded-md border p-3"
          onSubmit={(e) => {
            e.preventDefault();
            save(new FormData(e.currentTarget));
          }}
        >
          <CadenceFields
            value={cadence}
            onChange={(v) => {
              if (v) setCadence(v);
            }}
          />
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <label htmlFor="period-timezone">
              {t("IANA 时区", "IANA timezone")}
              <Input
                id="period-timezone"
                name="timezone"
                required
                defaultValue={c?.schedule.timezone ?? Intl.DateTimeFormat().resolvedOptions().timeZone}
              />
            </label>
            <label>
              {t("错过窗口时", "After a missed window")}
              <select className={field} name="misfire" defaultValue={c?.schedule.misfire ?? "latest"}>
                <option value="latest">{t("补最近一期", "Run latest")}</option>
                <option value="skip">{t("跳过", "Skip")}</option>
              </select>
            </label>
            <label htmlFor="period-window">
              {t("执行窗口（分钟）", "Window (minutes)")}
              <Input
                id="period-window"
                type="number"
                name="window"
                min={1}
                max={1440}
                required
                defaultValue={c?.schedule.window_minutes ?? 60}
              />
            </label>
            <label>
              {t("对比基准", "Baseline")}
              <select name="baseline" className={field} defaultValue={c?.baseline ?? "latest"}>
                <option value="latest">{t("衔接最新成果版本", "Latest period result")}</option>
                <option value="none">{t("每期独立执行（不衔接上期）", "Independent (no previous version)")}</option>
                <option value="fixed" disabled={!confirmed.length}>
                  {t("固定参考某个版本", "Pinned version")}
                </option>
              </select>
            </label>
            <label htmlFor="period-version">
              {t("指定对比基准（仅固定模式）", "Baseline (pinned only)")}
              <select id="period-version" name="version" className={field} defaultValue={c?.version || baseline}>
                {c?.version && !confirmed.some((v) => v.id === c.version) && (
                  <option value={c.version} disabled>
                    {t("原版本不可用，请重新选择", "Previous version unavailable")}
                  </option>
                )}
                {confirmed.map((v) => (
                  <option key={v.id} value={v.id}>
                    {v.label}
                  </option>
                ))}
              </select>
            </label>
            <label>
              {t("成果审批", "Baseline approval")}
              <select name="approval" className={field} defaultValue={c?.approval ?? "manual"}>
                <option value="manual">{t("本人确认", "Manual confirmation")}</option>
                <option value="review">{t("独立复核后本人确认", "Review then confirm manually")}</option>
              </select>
            </label>
            {(
              [
                ["calls", t("每期调用次数（0 不限）", "Calls per period (0 off)"), 80, 0, 10000],
                ["tokens", t("每期 Token（0 不限）", "Tokens per period (0 off)"), 500000, 0, 1000000000],
                ["micros", t("金额上限（USDT，0 不限）", "Cost cap (USDT, 0 off)"), 0, 0, 1000000000000],
                ["minutes", t("最长运行分钟数（0 不限）", "Runtime (minutes, 0 off)"), 60, 0, 10080],
                ["workers", t("每期 Worker 数", "Workers per task"), 2, 1, 16],
                ["concurrent", t("领域自动任务上限", "Concurrent domain tasks"), 1, 1, 32],
              ] as const
            ).map(([key, name, value, min, max]) => (
              <label htmlFor={`period-${key}`} key={key}>
                {name}
                <Input
                  id={`period-${key}`}
                  type="number"
                  inputMode={key === "micros" ? "decimal" : undefined}
                  placeholder={key === "micros" ? "0.00" : undefined}
                  required
                  min={min}
                  max={key === "micros" ? max / 1000000 : max}
                  name={key}
                  step={key === "micros" ? 0.000001 : 1}
                  defaultValue={key === "micros" ? decimalAmount(c?.limits.micros ?? 0) : (c?.limits[key] ?? value)}
                />
              </label>
            ))}
          </div>
          <label htmlFor="period-instructions">
            {t("每期补充要求", "Instructions for each period")}
            <Input id="period-instructions" name="instructions" maxLength={1000} defaultValue={c?.instructions} />
          </label>
          <p className="text-muted-foreground text-xs">
            {t(
              "同计划串行，繁忙时合并至最近一期。限额包含重试、模型回退与收尾。金额受限时，未定价模型会暂停任务。",
              "Runs are serial. Busy slots merge into the latest. Limits include retries, failover and wrap-up. A cost cap pauses unpriced calls.",
            )}
          </p>
          {edit?.enabled && !edit.waiting_for_baseline && (
            <p className="text-amber-700 text-sm dark:text-amber-300">
              {t(
                "保存后会重新计算下次执行时间，跳过旧计划中仍在排队的任务。正在执行的任务不受影响。",
                "Saving recalculates the next run and skips waiting slots. Running tasks continue.",
              )}
            </p>
          )}
          <div className="flex gap-2">
            <Button type="submit" disabled={busy} size="sm">
              {edit?.enabled ? t("保存并保持启用", "Save and keep enabled") : t("保存并预览", "Save and preview")}
            </Button>
            <Button variant="ghost" size="sm" type="button" onClick={() => setForm(false)}>
              {t("取消", "Cancel")}
            </Button>
          </div>
        </form>
      )}
      {pagedPlans.items.map((p) => (
        <div
          key={p.id}
          className="space-y-2 rounded-lg border border-background/70 bg-background/75 p-3 dark:border-white/10 dark:bg-background/40"
        >
          <div className="flex flex-wrap items-center gap-2">
            <strong>
              #{p.id} · R{p.revision} ·{" "}
              {p.waiting_for_baseline ? (
                <span className="text-amber-700 dark:text-amber-400">{t("等待对比基准", "Waiting for baseline")}</span>
              ) : p.enabled ? (
                t("已启用", "Enabled")
              ) : (
                t("未启用", "Disabled")
              )}
            </strong>
            <span>
              {cadenceLabel(frequency(p), zh)} · {p.config.schedule.timezone} ·{" "}
              {p.config.version ? `V${p.config.version}` : t("最新确认版", "Latest confirmed")}
            </span>
            <div className="ml-auto flex flex-wrap gap-2">
              <Button
                disabled={busy}
                size="sm"
                variant="ghost"
                onClick={() => {
                  setEdit(p);
                  setCadence(frequency(p));
                  setForm(true);
                  requestAnimationFrame(() => formTop.current?.scrollIntoView({ block: "nearest" }));
                }}
              >
                {t("修改周期", "Edit schedule")}
              </Button>
              <Button
                size="sm"
                disabled={busy || !baseline || p.waiting_for_baseline}
                variant="outline"
                onClick={() => action(p, "trial")}
              >
                {t("立即执行一次", "Run now")}
              </Button>
              <Button
                size="sm"
                disabled={busy}
                variant={p.enabled ? "outline" : "default"}
                onClick={() => action(p, p.enabled ? "pause" : "enable")}
              >
                {p.enabled ? t("暂停", "Pause") : !baseline ? t("提前启用", "Enable now") : t("确认启用", "Enable")}
              </Button>
            </div>
          </div>
          {p.waiting_for_baseline ? (
            <p className="text-muted-foreground">
              {t(
                "尚未安排下一次执行。确认基准后按此周期自动调度，无需再次启用。",
                "No next run yet. This schedule starts automatically when you confirm the baseline.",
              )}
            </p>
          ) : (
            <p className="text-muted-foreground">
              {!baseline
                ? t("假设现在确认基准并启用，预计未来三次", "Next three if confirmed and enabled now")
                : p.enabled || !p.config.interval
                  ? t("未来三次", "Next three")
                  : t("现在启用的未来三次（预估）", "Next three if enabled now (estimated)")}{" "}
              ·{" "}
              {p.preview
                .map((slot) =>
                  formatPlanSlot(slot, p.config.schedule.timezone, p.config.interval?.unit === "hours", zh),
                )
                .join(" · ")}
            </p>
          )}
          <p className="text-xs">
            {p.config.limits.minutes > 0 ? `${p.config.limits.minutes} min` : t("不限时", "No time limit")} ·{" "}
            {p.config.limits.calls > 0
              ? `${p.config.limits.calls} ${t("次调用", "calls")}`
              : t("调用不限", "Unlimited calls")}{" "}
            ·{" "}
            {p.config.limits.tokens > 0
              ? `${p.config.limits.tokens.toLocaleString()} tokens`
              : t("Token 不限", "Unlimited tokens")}{" "}
            · {p.config.limits.workers} Workers · {t("领域并发", "Domain concurrency")} {p.config.limits.concurrent} ·{" "}
            {p.config.limits.micros > 0 ? usdt(p.config.limits.micros) : t("未设金额上限", "No cost cap")} ·{" "}
            {p.config.approval === "review" ? t("需复核", "Review required") : t("本人确认", "Manual approval")}
          </p>
        </div>
      ))}
      <ListPager page={pagedPlans.page} pages={pagedPlans.pages} total={pagedPlans.total} onPage={pagedPlans.setPage} />
      <details className="rounded-lg border border-background/70 bg-background/75 p-3 dark:border-white/10 dark:bg-background/40">
        <summary className="cursor-pointer font-medium">
          <Bell className="mr-2 inline size-4" />
          {t("领域收件箱", "Domain inbox")} · {data.unread} {t("条未读", "unread")}
        </summary>
        <select
          aria-label={t("消息分类", "Category")}
          className={`${field} my-3 sm:max-w-60`}
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        >
          <option value="">{t("需要关注", "Needs attention")}</option>
          {["approval", "missing", "budget", "change", "summary"].map((key) => (
            <option key={key} value={key}>
              {label(key)}
            </option>
          ))}
        </select>
        {!visibleInbox.length && (
          <p className="text-muted-foreground">{t("本页没有此类消息", "No matching messages on this page")}</p>
        )}
        {pagedInbox.items.map((n) => (
          <div className="flex flex-wrap items-center gap-2 border-t py-2" key={n.id}>
            <span className={n.read_at ? "text-muted-foreground" : "font-semibold"}>
              {label(n.category)} · #{n.plan_id}
            </span>
            <span>{label(n.detail)}</span>
            <time dateTime={n.created_at} className="text-muted-foreground text-xs">
              {new Date(n.created_at).toLocaleString()}
            </time>
            <Link
              className="underline"
              href={
                n.category === "approval"
                  ? "/approvals/"
                  : n.version_id
                    ? `/research/?project=${project}&series=${n.series_id}&from=${n.source_version_id}&to=${n.version_id}`
                    : n.exploration_id
                      ? `/tasks/?project=${project}&id=${n.exploration_id}`
                      : `/research/?series=${n.series_id}`
              }
            >
              {t("查看", "Open")}
            </Link>
            {!n.read_at && (
              <Button
                className="ml-auto"
                size="sm"
                variant="ghost"
                disabled={busy}
                onClick={() =>
                  void change(async () => {
                    await runtimeMutate(`${base}/research-inbox/${n.id}/read`, {});
                    return "";
                  })
                }
              >
                {t("标为已读", "Mark read")}
              </Button>
            )}
          </div>
        ))}
        {cursor > 0 && (
          <Button size="sm" variant="ghost" onClick={() => setCursor(0)}>
            {t("最近消息", "Latest")}
          </Button>
        )}
        {data.inbox.length === 100 && (
          <Button size="sm" variant="ghost" onClick={() => setCursor(data.inbox[99].id)}>
            {t("更早消息", "Older messages")}
          </Button>
        )}
        <ListPager
          page={pagedInbox.page}
          pages={pagedInbox.pages}
          total={pagedInbox.total}
          onPage={pagedInbox.setPage}
        />
      </details>
      <details className="rounded-lg border border-background/70 bg-background/75 p-3 dark:border-white/10 dark:bg-background/40">
        <summary className="cursor-pointer font-medium">
          <History className="mr-2 inline size-4" />
          {t("领域触发记录与用量", "Domain runs and usage")}
        </summary>
        {!data.fires.length && <p className="mt-3 text-muted-foreground">{t("尚无记录", "No runs yet")}</p>}
        {pagedFires.items.map((f) => (
          <div key={f.id} className="mt-3 space-y-1 border-t pt-2">
            <p>
              #{f.plan_id} · R{f.plan_revision} · {new Date(f.slot ?? f.created_at).toLocaleString()} · {label(f.state)}{" "}
              · {label(f.reason)}
            </p>
            {f.exploration_id && (
              <p className="text-xs">
                <Link className="underline" href={`/tasks/?project=${project}&id=${f.exploration_id}`}>
                  #{f.exploration_id} · {label(f.task_status ?? "")}
                </Link>{" "}
                · V{f.source_version_id} · {f.limits.calls > 0 ? `${f.calls}/${f.limits.calls}` : f.calls}{" "}
                {t("次调用", "calls")} · {f.limits.tokens > 0 ? `${f.tokens}/${f.limits.tokens}` : f.tokens} tokens{" "}
                {f.estimated > 0 ? t("（含预留）", "(incl. reserves)") : ""} ·{" "}
                {f.cost_micros == null ? t("费用未知", "Cost unavailable") : usdt(f.cost_micros)}
              </p>
            )}
          </div>
        ))}
        <ListPager
          page={pagedFires.page}
          pages={pagedFires.pages}
          total={pagedFires.total}
          onPage={pagedFires.setPage}
        />
      </details>
    </section>
  );
}
