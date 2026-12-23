"use client";

import { useState } from "react";

import { CalendarClock } from "lucide-react";

import { ModuleBlock, ModuleCard, moduleInsetClass } from "@/components/console/detail-layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { runtimeMutate } from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";
import { cn } from "@/lib/utils";

import { usePanel, useText } from "./common";
import { selectClass } from "./credential-panel";

type Settings = {
  ai_enabled: boolean;
  on_change: boolean;
  daily: boolean;
  weekly: boolean;
  manual: boolean;
  hour: number;
  week_day: number;
  daily_limit: number;
  token_limit: number;
  revision: number;
};

function formatHour(hour: number) {
  return `${String(hour).padStart(2, "0")}:00`;
}

function AuditSchedule({ cfg, update }: { cfg: Settings; update: (change: Partial<Settings>) => void }) {
  const t = useText();
  const days = t(
    "周日 周一 周二 周三 周四 周五 周六",
    "Sunday Monday Tuesday Wednesday Thursday Friday Saturday",
  ).split(" ");
  const day = days[cfg.week_day];
  const time = formatHour(cfg.hour);
  const shared = cfg.daily && cfg.weekly;
  function summary() {
    if (shared) {
      return t(
        `每天 ${time} 增量巡检，${day}同时进行全量巡检。`,
        `Incremental checks run daily at ${time}. Full checks also run at that time every ${day}.`,
      );
    }
    if (cfg.daily) return t(`每天 ${time} 检查新确认的记忆。`, `Check newly confirmed memories daily at ${time}.`);
    return t(`每${day} ${time} 检查全部有效记忆。`, `Check all active memories every ${day} at ${time}.`);
  }
  return (
    <fieldset className="min-w-0 space-y-3">
      <legend className="mb-2 font-medium">{t("定时巡检", "Scheduled checks")}</legend>
      <div className="flex flex-wrap gap-x-6 gap-y-2">
        <label className="flex min-h-9 cursor-pointer items-center gap-2">
          <input type="checkbox" checked={cfg.daily} onChange={(e) => update({ daily: e.target.checked })} />
          {t("每日增量巡检", "Daily incremental check")}
        </label>
        <label className="flex min-h-9 cursor-pointer items-center gap-2">
          <input type="checkbox" checked={cfg.weekly} onChange={(e) => update({ weekly: e.target.checked })} />
          {t("每周全量巡检", "Weekly full check")}
        </label>
      </div>
      {(cfg.daily || cfg.weekly) && (
        <div className={cn(moduleInsetClass, "space-y-3 p-3")}>
          <div className="flex flex-wrap items-end gap-x-6 gap-y-3">
            <label className="grid gap-1.5 text-xs">
              {shared
                ? t("共用巡检时间（UTC+8）", "Shared check time (UTC+8)")
                : t("巡检时间（UTC+8）", "Check time (UTC+8)")}
              <select
                className={cn(selectClass, "min-w-36 tabular-nums")}
                value={cfg.hour}
                onChange={(e) => update({ hour: Number(e.target.value) })}
              >
                {Array.from({ length: 24 }, (_, i) => i).map((hour) => (
                  <option key={hour} value={hour}>
                    {formatHour(hour)}
                  </option>
                ))}
              </select>
            </label>
            {cfg.weekly && (
              <fieldset className="min-w-0 max-w-sm flex-1 basis-72">
                <legend className="mb-1.5 text-xs">{t("全量巡检日", "Full check day")}</legend>
                <div className="grid grid-cols-7 gap-1">
                  {[1, 2, 3, 4, 5, 6, 0].map((index) => (
                    <label key={index} className="relative">
                      <input
                        type="radio"
                        name="audit-weekday"
                        aria-label={days[index]}
                        className="peer absolute inset-0 size-full cursor-pointer opacity-0"
                        checked={cfg.week_day === index}
                        onChange={() => update({ week_day: index })}
                      />
                      <span className="flex h-9 items-center justify-center whitespace-nowrap rounded-md border bg-background text-xs peer-checked:border-primary peer-checked:bg-primary peer-checked:font-medium peer-checked:text-primary-foreground peer-hover:border-primary peer-focus-visible:ring-2 peer-focus-visible:ring-ring peer-focus-visible:ring-offset-2">
                        {days[index].slice(0, 3)}
                      </span>
                    </label>
                  ))}
                </div>
              </fieldset>
            )}
          </div>
          <p aria-live="polite" className="flex items-start gap-2 text-muted-foreground text-xs leading-5">
            <CalendarClock aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
            {summary()}
          </p>
        </div>
      )}
    </fieldset>
  );
}

export function MemoryAuditSettings({
  project,
  dependencyFailed,
  onSaved,
}: {
  project: string;
  dependencyFailed: (error: unknown) => boolean;
  onSaved: () => void;
}) {
  const t = useText();
  const path = `/api/v1/projects/${project}/knowledge/audit-settings`;
  const { data, status, replace, refresh } = usePanel<Settings>(path);
  const [draft, setDraft] = useState<Settings>();
  const [busy, wait] = useState(false);
  const [note, notice] = useState("");
  const cfg = draft ?? data;
  useDraftGuard(!!draft, true);
  const switches = [
    ["on_change", t("新增或修订记忆后检查", "Check new and revised memories")],
    ["manual", t("允许手动巡检单条记忆或整个领域", "Allow manual checks of one memory or the domain")],
  ] as const;
  function update(change: Partial<Settings>) {
    if (cfg) setDraft({ ...cfg, ...change });
    notice("");
  }
  async function save() {
    if (!draft || busy) return;
    wait(true);
    try {
      replace(await runtimeMutate<Settings>(path, draft, "PUT"));
      onSaved();
      setDraft(undefined);
      notice(t("巡检设置已保存", "Check settings saved"));
    } catch (e) {
      if (dependencyFailed(e)) {
        notice(
          t(
            "未保存。请检查上方的助手配置后重试，已保留修改。",
            "Changes kept. Check the agent settings above and retry.",
          ),
        );
        return;
      }
      refresh();
      setDraft(undefined);
      notice(t("保存失败，已请求最新配置，请核对后重试。", "Save failed. Check the latest settings and try again."));
    } finally {
      wait(false);
    }
  }
  return (
    <ModuleCard
      tone="teal"
      title={t("记忆质量巡检", "Memory quality checks")}
      description={t(
        "每次巡检先在本地检查重复、结构化冲突、实体重名和写法差异，不消耗 Token。两种检查共用下方触发方式和待处理列表。关闭某个触发方式会取消对应的未完成巡检。",
        "Every check starts with free local checks for duplicates, conflicts, shared names and inconsistent wording. Both methods share triggers and a review list. Disabling a trigger cancels its unfinished checks.",
      )}
    >
      {status}
      {cfg && (
        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <fieldset disabled={busy} className="min-w-0 space-y-4">
            <ModuleBlock title={t("基础检查 · 本地执行", "Basic checks · Local")}>
              <label className="flex min-h-9 cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={cfg.ai_enabled}
                  onChange={(e) => update({ ai_enabled: e.target.checked })}
                />
                {t("同时启用 AI 深度检查", "Include AI checks")}
              </label>
              <p className="text-muted-foreground text-xs leading-relaxed">
                {t(
                  "记忆管理助手会将脱敏后的正文、实体、关系、条件和时间等信息交给模型，判断语义重复、冲突、条件差异和时间演进，并复核结构化冲突。可能产生费用。建议不改变召回。",
                  "The memory agent sends redacted statements, entities, relations, conditions and dates to the model to assess duplicates, conflicts, differences in scope and changes over time. It also reviews structural conflicts. Charges may apply. Suggestions leave recall unchanged.",
                )}
              </p>
            </ModuleBlock>
            <AuditSchedule cfg={cfg} update={update} />
            <fieldset className="min-w-0">
              <legend className="mb-2 font-medium">{t("其他触发方式", "Other triggers")}</legend>
              <div className="flex flex-wrap gap-x-6 gap-y-2">
                {switches.map(([key, label]) => (
                  <label key={key} className="flex min-h-9 cursor-pointer items-center gap-2">
                    <input type="checkbox" checked={cfg[key]} onChange={(e) => update({ [key]: e.target.checked })} />
                    {label}
                  </label>
                ))}
              </div>
            </fieldset>
            {cfg.ai_enabled && (
              <fieldset className="min-w-0 space-y-2">
                <legend className="mb-2 font-medium text-muted-foreground text-xs tracking-wide">
                  {t("AI 深度检查用量", "AI usage limits")}
                </legend>
                <div className="grid gap-3 sm:grid-cols-2">
                  <label className="grid gap-1.5">
                    {t("每日批次上限", "Daily batch limit")}
                    <Input
                      type="number"
                      required
                      min={1}
                      max={10000}
                      value={cfg.daily_limit || ""}
                      onChange={(e) => update({ daily_limit: Number(e.target.value) })}
                    />
                  </label>
                  <label className="grid gap-1.5">
                    {t("每日估算 Token 预算（0 不限）", "Estimated daily tokens (0 for unlimited)")}
                    <Input
                      type="number"
                      required
                      min={0}
                      max={1000000000}
                      value={cfg.token_limit}
                      onChange={(e) => update({ token_limit: Number(e.target.value) })}
                    />
                  </label>
                </div>
                <p className="text-muted-foreground text-xs">
                  {t(
                    "增量从启用时开始。每批最多比较 5 对记忆，重试计入限额。批次开始前检查预算，最后一批可能超出预算。额度用完后次日继续。",
                    "Incremental checks start when enabled. Each batch compares up to 5 pairs. Retries count toward the limit. The last batch can exceed the estimate. Remaining work resumes the next day.",
                  )}
                </p>
              </fieldset>
            )}
          </fieldset>
          <div className="flex flex-wrap items-center gap-3">
            <Button size="sm" type="submit" disabled={!draft || busy}>
              {t("保存巡检设置", "Save check settings")}
            </Button>
            {note && <span role="status">{note}</span>}
          </div>
        </form>
      )}
    </ModuleCard>
  );
}
