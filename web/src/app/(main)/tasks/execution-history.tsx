"use client";

import { useEffect, useState } from "react";

import Link from "next/link";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { useLocale } from "@/lib/locale";
import { type Acceptance, runtimeFetch } from "@/lib/runtime-api";

import { ExecutionDiff, TaskAutomation } from "./automation";
import { stateLabel } from "./task-controls";

export type Execution = {
  key: string;
  task_key: string;
  exploration_id?: number;
  period_id?: number;
  ordinal: number;
  status: string;
  revision: number;
  source_version_id?: number;
  started_at: string;
  acceptance: string;
  acceptance_config?: Acceptance;
  summary: string;
  turbo_mode: boolean;
  restricted_writes: boolean;
};

export type UnifiedTask = {
  key: string;
  project_id: number;
  kind: "react" | "research";
  title: string;
  latest_execution: Execution | null;
  execution_count: number;
  triggers: { key: string; type: string; enabled: boolean; revision: number; next_at?: string }[];
  created_at: string;
};

export function tasksURL(project: string) {
  return `/api/v1/projects/${encodeURIComponent(project)}/workbench/tasks`;
}

export function taskURL(project: string, task: UnifiedTask) {
  const id = task.key.split(":")[1];
  return task.kind === "research"
    ? `/research/?project=${project}&series=${id}`
    : `/tasks/?project=${project}&id=${id}`;
}

export function ExecutionHistory({
  project,
  task,
  onClose,
  onRefresh,
}: {
  project: string;
  task: UnifiedTask;
  onClose: () => void;
  onRefresh: () => void;
}) {
  const { locale } = useLocale();
  const t = (cn: string, en: string) => (locale === "zh" ? cn : en);
  const [runs, setRuns] = useState<Execution[]>();
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);
  const url = taskURL(project, task);
  const base = `${tasksURL(project)}/${encodeURIComponent(task.key)}`;

  const triggerLabels: Record<string, string> = {
    manual: t("手动", "Manual"),
    schedule: t("定时", "Scheduled"),
    cron: t("定时", "Scheduled"),
    webhook: "Webhook",
    event: t("事件", "Event"),
  };
  const acceptanceLabels: Record<string, string> = {
    draft: t("草稿", "Draft"),
    accepted: t("已验收", "Accepted"),
    confirmed: t("已确认", "Confirmed"),
    validated: t("已校验", "Validated"),
    rejected: t("已驳回", "Rejected"),
    pending: t("待验收", "Pending"),
  };
  // biome-ignore lint/correctness/useExhaustiveDependencies: Refresh runs after testing a trigger
  useEffect(() => {
    setError("");
    const ctrl = new AbortController();
    runtimeFetch<{ executions: Execution[] }>(`${tasksURL(project)}/${encodeURIComponent(task.key)}/executions`, {
      signal: ctrl.signal,
      cache: "no-store",
    })
      .then((result) => {
        if (!ctrl.signal.aborted) setRuns(result.executions ?? []);
      })
      .catch((err) => {
        if (!ctrl.signal.aborted) setError(String(err));
      });
    return () => ctrl.abort();
  }, [project, task.key, reload]);
  const rootRun = runs?.find((r) => r.ordinal === 1);
  return (
    <Sheet
      open
      onOpenChange={(value) => {
        if (!value) onClose();
      }}
    >
      <SheetContent className="w-full! sm:max-w-xl!">
        <SheetHeader className="border-b p-5">
          <SheetTitle>
            {task.kind === "react" ? t("重复与历史", "Repeat & history") : t("执行历史", "History")} ·{" "}
            {runs?.length ?? task.execution_count}
          </SheetTitle>
          <SheetDescription className="break-words">{task.title}</SheetDescription>
        </SheetHeader>
        <div className="flex-1 space-y-4 overflow-y-auto px-5 pb-6 text-sm">
          {task.kind === "react" ? (
            <>
              <TaskAutomation
                base={base}
                project={project}
                checks={rootRun?.acceptance_config}
                restrictedWrites={rootRun?.restricted_writes ?? task.latest_execution?.restricted_writes}
                rootTurboMode={rootRun?.turbo_mode ?? task.latest_execution?.turbo_mode}
                onChanged={() => {
                  setReload((n) => n + 1);
                  onRefresh();
                }}
              />
              {runs && <ExecutionDiff base={base} runs={runs} />}
            </>
          ) : (
            <>
              <div className="flex flex-wrap gap-2">
                <Button asChild variant="outline" size="sm">
                  <Link href={`${url}&view=schedule`}>{t("研究周期计划", "Series schedule")}</Link>
                </Button>
                <Button asChild variant="outline" size="sm">
                  <Link href={`${url}&view=results`}>{t("研究版本对比", "Compare research versions")}</Link>
                </Button>
              </div>
              <div className="space-y-2">
                <h3 className="font-semibold">{t("触发方式", "Triggers")}</h3>
                {task.triggers.map((plan) => (
                  <div key={plan.key} className="flex flex-wrap items-center gap-2">
                    <Badge variant="secondary">{triggerLabels[plan.type] || plan.type}</Badge>
                    <span>{plan.enabled ? t("已启用", "Enabled") : t("已停用", "Disabled")}</span>
                    <span className="text-muted-foreground text-xs">r{plan.revision}</span>
                    {plan.next_at && (
                      <span className="text-muted-foreground text-xs">
                        {t("下次", "Next")} · {new Date(plan.next_at).toLocaleString(locale)}
                      </span>
                    )}
                  </div>
                ))}
              </div>
            </>
          )}
          {error && (
            <p role="alert" className="text-destructive">
              {error}
            </p>
          )}
          {!runs && !error && <p role="status">{t("正在加载…", "Loading…")}</p>}
          {runs?.length === 0 && <p className="text-muted-foreground">{t("暂无执行记录", "No executions yet")}</p>}
          <ol className="space-y-3">
            {runs?.map((run) => {
              const checks = run.acceptance_config;
              const policy = [
                checks?.file,
                checks?.command,
                checks?.url,
                checks?.artifact_id && `#${checks.artifact_id}`,
                checks?.review && t("复核", "Review"),
                checks?.confirm && t("人工确认", "Confirmation"),
              ].filter(Boolean);
              return (
                <li key={run.key} className="space-y-2 rounded-lg border p-3">
                  <div className="flex flex-wrap items-center gap-2">
                    <strong>
                      {task.kind === "research" ? t("研究期次", "Period") : t("执行", "Run")} #{run.ordinal}
                    </strong>
                    <Badge variant="outline">{stateLabel(run.status, locale)}</Badge>
                    {run.turbo_mode && <Badge>Turbo</Badge>}
                    {run.restricted_writes && <Badge variant="secondary">{t("限制写入", "Restricted writes")}</Badge>}
                  </div>
                  <p className="text-muted-foreground text-xs">
                    {new Date(run.started_at).toLocaleString(locale)} · {run.key} · r{run.revision}
                  </p>
                  {run.summary && <p className="whitespace-pre-wrap break-words">{run.summary}</p>}
                  {run.acceptance && (
                    <p>
                      {t("验收状态", "Acceptance")} · {acceptanceLabels[run.acceptance] || run.acceptance}
                    </p>
                  )}
                  {!!policy.length && (
                    <p className="break-all">
                      {t("验收条件", "Acceptance checks")} · {policy.join(" · ")}
                    </p>
                  )}
                  <div className="flex flex-wrap gap-2">
                    {run.exploration_id && (
                      <Button asChild size="sm" variant="outline">
                        <Link
                          href={`/tasks/?project=${project}&id=${run.exploration_id}${task.kind === "react" ? "&root=" + task.key.split(":")[1] : ""}`}
                        >
                          {t("执行详情", "Execution details")} #{run.exploration_id}
                        </Link>
                      </Button>
                    )}
                    {run.period_id && (
                      <Button asChild size="sm" variant="outline">
                        <Link href={`${url}&view=history&period=${run.period_id}`}>
                          {t("研究记录", "Period record")}
                        </Link>
                      </Button>
                    )}
                    {run.source_version_id && (
                      <Button asChild size="sm" variant="outline">
                        <Link href={`${url}&view=results&to=${run.source_version_id}`}>
                          {t("参考版本", "Source version")} V{run.source_version_id}
                        </Link>
                      </Button>
                    )}
                  </div>
                </li>
              );
            })}
          </ol>
        </div>
      </SheetContent>
    </Sheet>
  );
}
