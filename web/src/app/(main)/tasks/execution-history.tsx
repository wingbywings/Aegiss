"use client";

import { useEffect, useState } from "react";

import Link from "next/link";

import { ClampContent } from "@/components/console/clamp-content";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { useLocale } from "@/lib/locale";
import { type Acceptance, runtimeFetch, type TaskHandoff } from "@/lib/runtime-api";

import { ExecutionDiff, TaskAutomation } from "./automation";
import { stateLabel } from "./task-controls";

export type Execution = {
  key: string;
  task_key: string;
  exploration_id?: number;
  ordinal: number;
  status: string;
  revision: number;
  started_at: string;
  acceptance: string;
  acceptance_config?: Acceptance;
  summary: string;
  handoff?: TaskHandoff;
  trigger_reason?: string;
  turbo_mode: boolean;
  restricted_writes: boolean;
  workspace_bytes?: number;
};

export type UnifiedTask = {
  key: string;
  project_id: number;
  kind: "react";
  title: string;
  latest_execution: Execution | null;
  execution_count: number;
  triggers: { key: string; type: string; enabled: boolean; revision: number; next_at?: string }[];
  created_at: string;
  workspace_bytes?: number;
};

export function tasksURL(project: string) {
  return `/api/v1/projects/${encodeURIComponent(project)}/workbench/tasks`;
}

export function taskURL(project: string, task: UnifiedTask) {
  const id = task.key.split(":")[1];
  return `/tasks/?project=${project}&id=${id}`;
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
  const base = `${tasksURL(project)}/${encodeURIComponent(task.key)}`;

  // biome-ignore lint/correctness/useExhaustiveDependencies: Refresh runs after testing a trigger
  useEffect(() => {
    setError("");
    const ctrl = new AbortController();
    runtimeFetch<{ executions: Execution[] }>(`${base}/executions`, {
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
  }, [base, reload]);
  const rootRun = runs?.find((r) => r.ordinal === 1);
  return (
    <Sheet
      open
      onOpenChange={(value) => {
        if (!value) onClose();
      }}
    >
      <SheetContent className="w-full! gap-0 overflow-hidden sm:max-w-xl!">
        <SheetHeader className="max-h-[45%] shrink-0 overflow-y-auto border-b p-5">
          <SheetTitle>
            {t("持续运行与历史", "Continuity & history")} · {runs?.length ?? task.execution_count}
          </SheetTitle>
          <SheetDescription className="sr-only">{task.title}</SheetDescription>
          <ClampContent collapsedClassName="max-h-16" expandedClassName="max-h-40 overflow-y-auto">
            <p className="break-words text-muted-foreground text-sm">{task.title}</p>
          </ClampContent>
        </SheetHeader>
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 pb-6 text-sm">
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
                      {t("轮次", "Run")} #{run.ordinal}
                    </strong>
                    <Badge variant="outline">{stateLabel(run.status, locale)}</Badge>
                    {run.trigger_reason && <Badge variant="secondary">{run.trigger_reason}</Badge>}
                    {run.handoff?.goal_fulfilled && (
                      <Badge className="bg-emerald-600 text-white">{t("终极目标已达成", "Goal fulfilled")}</Badge>
                    )}
                    {run.turbo_mode && <Badge>Turbo</Badge>}
                    {run.restricted_writes && <Badge variant="secondary">{t("限制写入", "Restricted writes")}</Badge>}
                  </div>
                  <p className="text-muted-foreground text-xs">
                    {new Date(run.started_at).toLocaleString(locale)} · {run.key} · r{run.revision}
                  </p>
                  {run.summary && (
                    <ClampContent collapsedClassName="max-h-24">
                      <p className="whitespace-pre-wrap break-words">{run.summary}</p>
                    </ClampContent>
                  )}
                  {run.handoff && (
                    <div className="space-y-1 rounded-md bg-muted/50 p-2.5 text-xs">
                      <p className="font-medium">{t("交接状态", "Handoff")}</p>
                      <ClampContent collapsedClassName="max-h-24">
                        <p className="whitespace-pre-wrap break-words">{run.handoff.progress_summary}</p>
                        {run.handoff.next_actions && (
                          <p className="whitespace-pre-wrap break-words text-muted-foreground">
                            {t("下一轮跟进：", "Next: ")}
                            {run.handoff.next_actions}
                          </p>
                        )}
                      </ClampContent>
                    </div>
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
                          href={`/tasks/?project=${project}&id=${run.exploration_id}&root=${task.key.split(":")[1]}`}
                        >
                          {t("执行详情", "Execution details")} #{run.exploration_id}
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
