"use client";
import { useState } from "react";

import { Pause, Play, RotateCcw, Square } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import { controlExploration, type Exploration, type ExplorationNode, RuntimeAPIError } from "@/lib/runtime-api";
import { statusBadgeClass, statusTextColors } from "@/lib/task-status";

const labels: Record<string, string> = {
  open: "进行中",
  running: "执行中",
  idle: "空闲",
  connecting: "连接中",
  waiting: "等待中",
  approval: "待审批",
  queued: "排队中",
  decomposing: "拆解目标中",
  planning: "规划中",
  verifying: "核验中",
  finalizing: "收尾核验中",
  achieved: "已完成",
  paused: "已暂停",
  cancelled: "已终止",
  failed: "失败",
  blocked: "受阻",
  exhausted: "已耗尽",
  done: "已完成",
  stopped: "已停止",
  met: "已验证",
  abandoned: "已放弃",
  confirmed: "已确认",
  deleted: "已删除",
  archived: "已归档",
};
export function stateLabel(state: string, locale: string) {
  if (locale === "zh") return labels[state] ?? state;
  return state === "approval" ? "Awaiting approval" : state;
}
export const intentColors: Record<string, string> = statusTextColors;

export function TaskStatus({ task, stacked = false }: { task: Exploration; stacked?: boolean }) {
  const { locale } = useLocale();
  const { status: state, blocked_intents: blocked, exhausted_intents: exhausted } = task;
  const color = statusBadgeClass(state);
  return (
    <div
      className={
        stacked
          ? "flex min-w-22 flex-col items-start gap-1.5 sm:w-max lg:max-xl:max-w-32"
          : "flex flex-wrap items-center gap-2"
      }
    >
      <Badge variant="outline" className={`${color} border-transparent`}>
        <span className="size-1.5 rounded-full bg-current" />
        {stateLabel(state, locale)}
      </Badge>
      {(blocked > 0 || exhausted > 0) && (
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 whitespace-nowrap text-xs tabular-nums">
          <span className={stacked ? "text-muted-foreground max-sm:w-full" : "text-muted-foreground"}>
            {locale === "zh" ? "子任务" : "Subtasks"}
          </span>
          {blocked > 0 && (
            <span
              className={intentColors.blocked}
              title={
                locale === "zh" ? "子任务执行受阻，可在会话中查看原因" : "See Sessions for the cause of each block."
              }
            >
              {blocked} {stateLabel("blocked", locale)}
            </span>
          )}
          {exhausted > 0 && (
            <span
              className={intentColors.exhausted}
              title={locale === "zh" ? "子任务已达到轮次或时间上限" : "Subtasks reached their turn or time limit."}
            >
              {exhausted} {stateLabel("exhausted", locale)}
            </span>
          )}
        </div>
      )}
    </div>
  );
}
export function field(n: ExplorationNode, k = "summary") {
  const v = (n.payload as Record<string, unknown> | null)?.[k];
  return typeof v === "string" ? v : "";
}
function formatTaskControlError(err: unknown, locale: "zh" | "en"): string {
  if (err instanceof RuntimeAPIError) {
    switch (err.code) {
      case "research_period_terminal":
        return locale === "zh"
          ? "周期研究任务结束后不可原地重启，请前往「连续研究 → 周期研究计划」点击「立即执行一次」以独立预算重新触发。"
          : "Ended recurring research periods cannot be restarted in place. Trigger a new run from Continuous Research → Recurring plan.";
      case "research_period_expired":
        return locale === "zh"
          ? "该周期研究任务已超过截止时间，无法继续恢复，请在周期研究计划中重新触发新一期。"
          : "This recurring research period has passed its deadline and cannot be resumed. Trigger a new run from the recurring plan.";
      case "research_period_source_unavailable":
        return locale === "zh"
          ? "该周期研究任务依赖的基线版本不可用或已撤回，无法恢复。"
          : "The baseline version for this research period is unavailable or withdrawn.";
      case "research_period_worker_limit":
        return locale === "zh"
          ? "Worker 数量超过该周期研究计划允许的上限。"
          : "Worker count exceeds the limit configured in the recurring research plan.";
      case "revision_changed":
        return locale === "zh"
          ? "任务状态已变更，请刷新页面后重试。"
          : "Task state has changed. Refresh the page and try again.";
      default:
        return err.message;
    }
  }
  return err instanceof Error ? err.message : String(err);
}

export function TaskControls({
  task,
  reload,
  compact = false,
}: {
  task: Exploration;
  reload: () => Promise<void>;
  compact?: boolean;
}) {
  const { locale } = useLocale();
  const copy = consoleCopy[locale].tasks;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const paused = task.status === "paused";
  const active = task.status === "open" || paused;
  const restartable = task.status === "cancelled" || task.status === "failed" || task.status === "achieved";
  if (!active && !restartable) return null;
  async function run(action: "pause" | "resume" | "cancel" | "restart") {
    if (
      action === "cancel" &&
      !window.confirm(
        locale === "zh"
          ? `确认停止任务 #${task.id}？停止后可随时重启。`
          : `Stop task #${task.id}? You can restart it later.`,
      )
    )
      return;
    setBusy(true);
    setError("");
    try {
      await controlExploration(task.id, action);
      await reload();
    } catch (e) {
      setError(formatTaskControlError(e, locale));
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className={compact ? "flex items-center gap-1" : "flex flex-wrap items-center gap-2"}>
      {restartable && (
        <Button
          size="sm"
          variant="outline"
          title={copy.restart}
          aria-label={compact ? `${copy.restart} #${task.id}` : copy.restart}
          disabled={busy}
          onClick={() => void run("restart")}
        >
          <RotateCcw />
          {copy.restart}
        </Button>
      )}
      {active && (
        <>
          <Button size="sm" variant="outline" disabled={busy} onClick={() => void run(paused ? "resume" : "pause")}>
            {paused ? <Play /> : <Pause />}
            {paused ? copy.resume : copy.pause}
          </Button>
          <Button
            size="sm"
            title={copy.abort}
            aria-label={compact ? `${copy.abort} #${task.id}` : copy.abort}
            variant="outline"
            className="text-destructive"
            disabled={busy}
            onClick={() => void run("cancel")}
          >
            <Square />
            {copy.abort}
          </Button>
        </>
      )}
      {error && (
        <span role="alert" className="text-xs text-destructive">
          {error}
        </span>
      )}
    </div>
  );
}
