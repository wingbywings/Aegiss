"use client";

import { useEffect, useState } from "react";

import { ModuleCard } from "@/components/console/detail-layout";
import { SIDE_QUESTION_DIALOG_CLASS, SideQuestionWorkspace } from "@/components/console/side-question-workspace";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { pauseReportContent } from "@/lib/agent-activity";
import { useLocale } from "@/lib/locale";
import { type Exploration, runtimeFetch } from "@/lib/runtime-api";

type Report = {
  state: "pending" | "ready" | "none";
  incident?: string;
  started_at?: string;
  resumed_at?: string;
  as_of: string;
  legacy: boolean;
  cause?: string;
  root_attempt?: number;
  total: number;
  unreviewed: number;
  approvals: number;
  confirmed: number;
  failed: number;
  offset: number;
  attempts: { id: number; cause?: string; state: string; started_at: string; finished_at?: string }[];
  items: {
    kind: string;
    id: number;
    tool?: string;
    attempt_id: number;
    late_ms?: number;
    exit_code?: number;
    size_bytes?: number;
    state?: string;
    resolved_at?: string;
    resolution?: string;
    cancellation?: string;
    approval_status?: string;
    started_at?: string;
    finished_at?: string;
    returned_at?: string;
  }[];
  resources: {
    at: string;
    state: string;
    container: string;
    memory_limit?: number;
    oom_flag: boolean;
    exit_code?: number;
    started_at?: string;
    finished_at?: string;
  }[];
  requests: { requested_at: string; actor: string; attempt_id: number; reason?: string; accepted: boolean }[];
};
type Metrics = {
  as_of: string;
  attempts: number;
  pauses: number;
  unknown: number;
  settled: number;
  pending: number;
  terminated: number;
  terminated_unknown: number;
  unknown_percent: number | null;
  pauses_per_100: number | null;
  terminated_unknown_percent: number | null;
  unlinked_events: number;
  undated_events: number;
  manual_pauses: number;
  by_cause: Record<string, number>;
  notifications: number;
  affected_attempts: number;
  reviewed_receipts: number;
  by_tool: { tool: string; unknown: number; settled: number }[];
  requests: {
    actor: string;
    reason?: string;
    requested: number;
    accepted: number;
    terminated: number;
    pauses: number;
  }[];
  recent: { id: string; cause: string; started_at: string }[];
};
type Props = { task: Exploration; version: number; onReview: () => void };

function useSnapshot<T>(url: string, version: number) {
  const [snapshot, setSnapshot] = useState<{ url: string; data: T }>();
  const [error, setError] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    const timer = window.setTimeout(
      () => {
        runtimeFetch<T>(url, { cache: "no-store", signal: controller.signal })
          .then((data) => {
            if (!controller.signal.aborted) {
              setSnapshot({ url, data });
              setError(false);
            }
          })
          .catch(() => {
            if (!controller.signal.aborted) setError(true);
          });
      },
      version === 0 ? 0 : 100,
    );
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [url, version]);
  return { data: snapshot?.url === url ? snapshot.data : undefined, error };
}

function causeName(code: string | undefined, zh: boolean) {
  const labels: Record<string, [string, string]> = {
    planner_kill: ["Planner 终止执行", "Planner stopped a worker"],
    operator_kill: ["用户终止执行", "Operator stopped a worker"],
    worker_timeout: ["Worker 超时", "Worker timeout"],
    task_timeout: ["任务超时", "Task timeout"],
    user_pause: ["用户暂停", "Operator pause"],
    approval: ["等待审批", "Awaiting approval"],
    recovery: ["服务恢复时发现未确认操作", "Unconfirmed operation on recovery"],
    cascade_pause: ["连带中断", "Interrupted by task pause"],
    uncertain_operation: ["操作结果未知", "Unconfirmed outcome"],
  };
  return code ? (labels[code]?.[zh ? 0 : 1] ?? code) : zh ? "原因未记录" : "Cause unavailable";
}
const timestamp = (v?: string) => (v ? new Date(v).toLocaleString() : "—");

export function PauseReport({ task, version, onReview, incident = "" }: Props & { incident?: string }) {
  const { locale } = useLocale();
  const zh = locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const [offset, setOffset] = useState(0);
  const [expanded, setExpanded] = useState(false);
  const [asking, setAsking] = useState(false);
  const [atOpen, setAtOpen] = useState("");
  const [retry, setRetry] = useState(0);
  const url = `/api/v1/explorations/${task.id}/pause-report?project_id=${task.project_id}&offset=${offset}&incident=${encodeURIComponent(incident)}`;
  const { data: r, error } = useSnapshot<Report>(url, version + retry);
  const askDialog = (
    <Dialog open={asking} onOpenChange={setAsking}>
      <DialogContent className={SIDE_QUESTION_DIALOG_CLASS} aria-describedby={undefined}>
        <DialogHeader className="border-b px-5 py-4">
          <DialogTitle>{t("询问 Planner · 只读", "Ask Planner · Read only")}</DialogTitle>
          {r && pauseReportContent(r) !== atOpen && (
            <p className="text-sm">
              {t(
                "报告已更新，已有回答保留原时间。",
                "Report updated. Earlier answers reflect their original snapshots.",
              )}
            </p>
          )}
        </DialogHeader>
        <SideQuestionWorkspace mode="exploration" targetId={task.id} />
      </DialogContent>
    </Dialog>
  );
  const reload = (
    <Button size="sm" variant="outline" onClick={() => setRetry((n) => n + 1)}>
      {t("刷新报告", "Refresh report")}
    </Button>
  );
  if (error)
    return (
      <div role="alert">
        {t("无法读取中断报告", "Report unavailable")} {reload}
        {askDialog}
      </div>
    );
  if (!r || r.state === "none") return asking ? askDialog : null;
  const sample = r.resources.at(-1);
  return (
    <ModuleCard
      tone="amber"
      title={incident ? t("历史中断报告", "Historical pause") : t("保护性暂停", "Protective pause")}
      actions={reload}
    >
      <div className="space-y-3 text-sm">
        <p className="font-medium">
          {causeName(r.cause, zh)} {r.root_attempt && ` · #${r.root_attempt}`} · {r.unreviewed}{" "}
          {t("条回执待核对", "unreviewed receipts")} · {r.approvals} {t("条关联审批", "linked approvals")}
        </p>
        {r.state === "pending" && <p>{t("暂停记录生成中", "Pause record pending")}</p>}
        {r.legacy && (
          <p>
            {t(
              "历史关联不完整，无法确认全部受影响的执行。",
              "Historical links are incomplete. Some attempts may be missing.",
            )}
          </p>
        )}
        <p className="text-xs">
          {t("受影响执行的回执", "Receipts of affected attempts")} · {r.confirmed} {t("成功", "successful")} ·{" "}
          {r.failed} {t("失败", "failed")} · {t("数据截至", "As of")} {timestamp(r.as_of)}
        </p>
        <details open={expanded} onToggle={(event) => setExpanded(event.currentTarget.open)}>
          <summary className="cursor-pointer font-medium">
            {t("查看执行时间线和回执", "Timeline and receipts")} ({r.total})
          </summary>
          <div className="mt-2 space-y-2 wrap-anywhere text-xs">
            <p>
              {t("暂停时间", "Paused")} {timestamp(r.started_at)}
              {r.resumed_at && (
                <>
                  {" "}
                  · {t("恢复时间", "Resumed")} {timestamp(r.resumed_at)}
                </>
              )}
            </p>
            {r.requests.map((q) => (
              <p key={q.requested_at}>
                {timestamp(q.requested_at)} · {q.actor} → #{q.attempt_id} ·{" "}
                {q.accepted ? t("已接收终止请求", "Stop requested") : t("请求未接受", "Request rejected")} ·{" "}
                {q.reason ?? t("原因未提供", "No reason supplied")}
              </p>
            ))}
            {r.attempts.map((a) => (
              <p key={a.id}>
                #{a.id} · {causeName(a.cause, zh)} · {timestamp(a.started_at)} → {timestamp(a.finished_at)}
              </p>
            ))}
            {r.items.map((item) => (
              <div key={`${item.kind}-${item.id}`} className="border-t pt-2">
                {item.kind === "approval" ? (
                  <p>
                    {t("审批", "Approval")} #{item.id} · {item.approval_status ?? "—"}
                  </p>
                ) : (
                  <>
                    <p>
                      {t("回执", "Receipt")} #{item.id} · {t("执行", "Attempt")} #{item.attempt_id ?? "—"} · {item.tool}{" "}
                      · {item.state} · {item.resolved_at ? t("已人工核对", "Reviewed") : t("待核对", "Pending review")}
                    </p>
                    {item.resolved_at && (
                      <p>
                        {timestamp(item.resolved_at)} ·{" "}
                        {item.resolution === "operator_observed_effect"
                          ? t("人工记录为已生效", "Operator observed an effect")
                          : item.resolution === "operator_observed_no_effect"
                            ? t("人工记录为未生效", "Operator observed no effect")
                            : t("人工结论未记录", "Review result unavailable")}
                      </p>
                    )}
                    <p>
                      {timestamp(item.started_at)} → {timestamp(item.finished_at)} · {t("工具返回", "Returned")}{" "}
                      {timestamp(item.returned_at)}
                      {item.size_bytes != null && item.returned_at && ` · ${item.size_bytes} B`}
                      {item.exit_code != null && ` · ${t("退出码", "Exit")} ${item.exit_code}`}
                      {item.late_ms != null && ` · +${item.late_ms} ms`}
                      {item.cancellation && (
                        <>
                          {" "}
                          · {t("取消原因", "Cancellation")} {causeName(item.cancellation, zh)}
                        </>
                      )}
                    </p>
                  </>
                )}
              </div>
            ))}
            {r.total > 20 && (
              <div className="flex gap-2">
                <Button size="sm" disabled={!offset} onClick={() => setOffset(offset - 20)}>
                  {t("上一页", "Previous")}
                </Button>
                <Button size="sm" disabled={offset + 20 >= r.total} onClick={() => setOffset(offset + 20)}>
                  {t("下一页", "Next")}
                </Button>
              </div>
            )}
            {sample && (
              <p>
                {t("沙箱快照", "Sandbox snapshot")} {timestamp(sample.at)} · {sample.container} · {sample.state} ·{" "}
                {sample.memory_limit ? Math.round(sample.memory_limit / 1048576) : "—"} MiB · OOM{" "}
                {String(sample.oom_flag)} · {t("退出码", "Exit")} {sample.exit_code ?? "—"} ·{" "}
                {timestamp(sample.started_at)} → {timestamp(sample.finished_at)}
              </p>
            )}
            <p>
              {t(
                "沙箱快照不含完整事件历史，无法单独证明暂停原因。",
                "Sandbox samples lack full event history and cannot establish causality.",
              )}
            </p>
          </div>
        </details>
        <div className="flex flex-wrap gap-2">
          {!incident && (
            <Button
              size="sm"
              onClick={() => {
                setAtOpen(pauseReportContent(r));
                setAsking(true);
              }}
            >
              {t("询问 Planner", "Ask Planner")}
            </Button>
          )}
          <Button size="sm" variant="outline" onClick={onReview}>
            {t("查看核对记录", "Review records")}
          </Button>
        </div>
      </div>
      {askDialog}
    </ModuleCard>
  );
}

export function PauseMetrics(props: Props) {
  const { locale } = useLocale();
  const zh = locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const { task, version } = props;
  const [key, setKey] = useState("");
  const { data: m, error } = useSnapshot<Metrics>(
    `/api/v1/projects/${task.project_id}/pause-metrics?task_id=${task.id}`,
    version,
  );
  if (error) return <p>{t("暂停统计暂不可用", "Pause metrics unavailable")}</p>;
  if (!m) return null;
  const stat = (label: string, rate: number | null, n: number, d: number, unit = "") => (
    <div className="space-y-1">
      <p className="text-muted-foreground text-xs">{label}</p>
      <p className="text-lg tabular-nums">
        {rate == null ? t("无样本", "No sample") : `${rate}${unit}`}{" "}
        <span className="text-muted-foreground text-xs">
          ({n}/{d})
        </span>
      </p>
    </div>
  );
  return (
    <ModuleCard title={t("暂停统计 · 近 24 小时", "Pauses · Last 24 hours")}>
      <div className="grid gap-3 sm:grid-cols-3">
        {stat(
          t("每百次执行的保护性暂停", "Protective pauses per 100 attempts"),
          m.pauses_per_100,
          m.pauses,
          m.attempts,
        )}
        {stat(t("未知回执占比", "Unknown receipts"), m.unknown_percent, m.unknown, m.settled, "%")}
        {stat(
          t("Planner 终止后有未知回执", "Planner stops with unknown receipts"),
          m.terminated_unknown_percent,
          m.terminated_unknown,
          m.terminated,
          "%",
        )}
      </div>
      <p className="mt-2 text-muted-foreground text-xs">
        {t("数据截至", "As of")} {timestamp(m.as_of)} · {t("人工暂停", "Manual pauses")} {m.manual_pauses} ·{" "}
        {t("待结算回执", "Pending receipts")} {m.pending} · {t("未关联事件", "Unlinked events")} {m.unlinked_events} ·{" "}
        {t("无日期记录（全部）", "Undated (all)")} {m.undated_events}
      </p>
      <details className="mt-3 text-xs">
        <summary className="cursor-pointer font-medium">{t("原因和执行统计", "Causes and attempts")}</summary>
        <div className="mt-2 space-y-2">
          <p>
            {t("受影响执行", "Affected attempts")} {m.affected_attempts} · {t("通知", "Notices")} {m.notifications} ·{" "}
            {t("已核对回执", "Reviewed receipts")} {m.reviewed_receipts}
          </p>
          {Object.entries(m.by_cause).map(([code, n]) => (
            <p key={code}>
              {causeName(code, zh)} · {n}
            </p>
          ))}
          {m.requests.map((q) => (
            <p key={JSON.stringify([q.actor, q.reason])}>
              {q.actor} · {q.reason ?? t("原因未提供", "Reason unavailable")} · {t("终止请求", "Stop requests")}{" "}
              {q.requested} · {t("已接受", "Accepted")} {q.accepted} · {t("实际终止", "Stopped")} {q.terminated} ·{" "}
              {t("暂停", "Pauses")} {q.pauses}
            </p>
          ))}
          <p>{t("未知回执 / 已结算回执", "Unknown / settled receipts")}</p>
          {m.by_tool.map((row) => (
            <p key={row.tool}>
              {row.tool} · {row.unknown}/{row.settled}
            </p>
          ))}
        </div>
      </details>
      <div className="mt-2 flex flex-wrap gap-2">
        {m.recent.map((p) => (
          <Button
            key={p.id}
            size="sm"
            variant={key === p.id ? "secondary" : "outline"}
            onClick={() => setKey(key === p.id ? "" : p.id)}
          >
            {timestamp(p.started_at)} · {causeName(p.cause, zh)}
          </Button>
        ))}
      </div>
      {key && <PauseReport key={key} {...props} incident={key} />}
    </ModuleCard>
  );
}
