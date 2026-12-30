"use client";

import { useEffect, useState } from "react";

import { ModuleCard } from "@/components/console/detail-layout";
import { Button } from "@/components/ui/button";
import { useLocale } from "@/lib/locale";
import { type Exploration, type Receipt, runtimeFetch } from "@/lib/runtime-api";

export function InterruptReviews({ task, version }: { task: Exploration; version: number }) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const reasons: Record<string, string> = {
    planner_kill: t("Planner 终止执行", "Stopped by Planner"),
    cascade_pause: t("保护性暂停导致连带中断", "Interrupted by protective pause"),
    worker_timeout: t("Worker 超时", "Worker timeout"),
    task_timeout: t("任务超时", "Task timeout"),
    user_pause: t("用户暂停", "Operator pause"),
    operator_input: t("等待用户输入", "Awaiting operator input"),
    recovery: t("服务重启恢复", "Startup recovery"),
    server_shutdown: t("服务关闭", "Server shutdown"),
    uncertain_operation: t("操作结果未知", "Unconfirmed operation"),
  };
  const [rows, setRows] = useState<Receipt[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [before, setBefore] = useState(0);
  const [refresh, setRefresh] = useState(0);
  const base = `/api/v1/explorations/${task.id}/receipts`;
  const url = `${base}?interrupt=pause&before=${before}&snapshot=${encodeURIComponent(task.updated_at)}&refresh=${refresh}-${version}`;

  useEffect(() => {
    const controller = new AbortController();
    setRows([]);
    runtimeFetch<{ items: Receipt[] }>(url, {
      cache: "no-store",
      signal: controller.signal,
    })
      .then(({ items }) => {
        if (!controller.signal.aborted) setRows(items);
      })
      .catch((err) => {
        if (!controller.signal.aborted) setError(String(err));
      });
    return () => controller.abort();
  }, [url]);

  async function review(r: Receipt, applied: boolean) {
    const outcome = applied ? t("已生效", "effect observed") : t("未生效", "no effect observed");
    if (
      !window.confirm(
        t(
          `将回执 #${r.id} 的人工核对结果记为「${outcome}」？提交后无法修改。`,
          `Record “${outcome}” for receipt #${r.id}? This decision is final.`,
        ),
      )
    )
      return;
    setBusy(true);
    setError("");
    try {
      await runtimeFetch(`${base}/${r.id}/review`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ revision: r.revision, applied }),
      });
    } catch (err) {
      setError(String(err));
    } finally {
      setBusy(false);
      setRefresh((n) => n + 1);
    }
  }
  if (!rows.length && !error && !before) return null;
  return (
    <ModuleCard
      tone="amber"
      title={t("中断操作核对", "Interrupted operations")}
      description={t(
        "请先在会话中核实操作影响。记录核对结果不会改写原始回执或恢复任务。无法确认时请保留待核对状态。",
        "Check the effects in Sessions before recording a decision. Review preserves the original receipt and does not resume the task. Leave uncertain outcomes pending.",
      )}
    >
      {error && (
        <p role="alert" className="text-destructive text-sm">
          {error}
        </p>
      )}
      <div className="divide-y">
        {rows.map((r) => {
          const audit = r.interrupt;
          if (!audit) return null;
          return (
            <div key={r.id} className="flex flex-wrap items-center justify-between gap-2 py-3 text-sm">
              <div>
                <p className="font-medium">
                  {t("回执", "Receipt")} #{r.id} · {r.tool} · {t("执行", "Attempt")} #{r.attempt_id} ·{" "}
                  {audit.cause ? (reasons[audit.cause] ?? audit.cause) : t("原因未记录", "Cause unavailable")}
                </p>
                <p className="text-muted-foreground text-xs">
                  {new Date(r.started_at).toLocaleString()} · {t("原始状态", "Original state")} {r.state}
                  {audit.resumed_at &&
                    ` · ${t("任务已恢复于", "Resumed")} ${new Date(audit.resumed_at).toLocaleString()}`}
                </p>
                {r.observation && (
                  <p className="text-muted-foreground text-xs">
                    {t("工具返回时间", "Tool returned")} {new Date(r.observation.returned_at).toLocaleString()}
                    {r.observation.exit_code != null && ` · ${t("退出码", "Exit code")} ${r.observation.exit_code}`}
                    {r.observation.http_status != null && ` · HTTP ${r.observation.http_status}`}
                  </p>
                )}
              </div>
              {audit.resolved_at ? (
                <span>
                  {audit.resolution === "operator_observed_effect"
                    ? t("已核对 · 已生效", "Reviewed · effect observed")
                    : t("已核对 · 未生效", "Reviewed · no effect observed")}
                </span>
              ) : (
                <div className="flex items-center gap-2">
                  <span className="text-muted-foreground">{t("待核对", "Pending")}</span>
                  {(audit.activity_id ?? audit.resumed_at) && (
                    <>
                      <Button size="sm" variant="outline" disabled={busy} onClick={() => void review(r, true)}>
                        {t("确认已生效", "Effect observed")}
                      </Button>
                      <Button size="sm" variant="outline" disabled={busy} onClick={() => void review(r, false)}>
                        {t("确认未生效", "No effect observed")}
                      </Button>
                    </>
                  )}
                </div>
              )}
            </div>
          );
        })}
      </div>
      {before > 0 && (
        <Button variant="ghost" onClick={() => setBefore(0)}>
          {t("返回最新", "Latest")}
        </Button>
      )}
      {rows.length === 100 && (
        <Button variant="ghost" onClick={() => setBefore(rows[rows.length - 1].id)}>
          {t("更早记录", "Older")}
        </Button>
      )}
    </ModuleCard>
  );
}
