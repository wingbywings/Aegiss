"use client";

import { useCallback, useEffect, useState } from "react";

import Link from "next/link";

import { ModuleBlock } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useLocale } from "@/lib/locale";
import { getSandboxStatus, type SandboxStatus, taskSandboxAction } from "@/lib/runtime-api";

export function TaskSandboxControl({ taskId }: { taskId: number }) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const [status, setStatus] = useState<SandboxStatus | null>(null);
  const [busy, setBusy] = useState(true);
  const [err, setErr] = useState("");

  const load = useCallback(async () => {
    setBusy(true);
    setErr("");
    try {
      setStatus(await getSandboxStatus());
    } catch (e) {
      setStatus(null);
      setErr(String(e));
    } finally {
      setBusy(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  async function runAction(action: "start" | "stop" | "remove" | "reset") {
    setBusy(true);
    setErr("");
    try {
      await taskSandboxAction(taskId, action);
      await load();
    } catch (e) {
      setErr(String(e));
      setBusy(false);
    }
  }

  const container = status?.containers?.find((c) => c.scope === "task" && c.owner_id === String(taskId));
  const running = container?.state === "running";
  const local = status?.mode === "local";

  const docker = status?.mode === "docker" ? status : null;
  const ready = docker?.enabled && docker.available && !docker.error;

  return (
    <section className="space-y-3 text-sm" aria-busy={busy}>
      <ModuleBlock>
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-medium">{t("执行模式", "Execution mode")}</span>
          {status && (
            <Badge variant="secondary">{local ? t("本地模式", "Local") : t("Docker 沙箱", "Docker sandbox")}</Badge>
          )}
          <div className="ml-auto flex items-center gap-2">
            <Button asChild size="sm" variant="outline">
              <Link href="/settings/?tab=sandbox">{t("实例沙箱设置", "Instance sandbox settings")}</Link>
            </Button>
            <Button size="sm" variant="secondary" disabled={busy} onClick={load}>
              {busy ? t("处理中…", "Working…") : t("刷新", "Refresh")}
            </Button>
          </div>
        </div>
      </ModuleBlock>
      {err && (
        <p role="alert" className="break-words text-destructive">
          {err}
        </p>
      )}
      {local && (
        <ModuleBlock title={t("本地执行", "Local execution")}>
          {(status?.available === false || Boolean(status?.error)) && (
            <p role="alert" className="break-words text-destructive">
              {t(
                "当前环境本地命令隔离不可用，Bash 与本地 stdio MCP 将无法执行。",
                "Local command isolation is unavailable in this environment; Bash and local stdio MCP cannot run.",
              )}
              {status?.error ? ` ${status.error}` : ""}
            </p>
          )}
          <dl className="grid grid-cols-[auto_1fr] gap-x-5 gap-y-3">
            <dt className="text-muted-foreground">{t("任务目录", "Task directory")}</dt>
            <dd className="min-w-0 break-all">
              <code>explorations/{taskId}/</code>{" "}
              <span className="text-muted-foreground">
                {t("（相对于实例数据目录）", "(relative to the instance data directory)")}
              </span>
            </dd>
            <dt className="text-muted-foreground">{t("文件访问", "File access")}</dt>
            <dd>
              {t(
                "内置文件工具只能访问本任务目录及其子目录。",
                "Built-in file tools are restricted to this task directory and its subdirectories.",
              )}
            </dd>
            <dt className="text-muted-foreground">{t("命令执行", "Commands")}</dt>
            <dd>
              {t(
                "Bash 命令通过系统沙箱（macOS sandbox-exec / Linux bubblewrap）限制在工作区中运行；若环境不支持且未启用 Docker 沙箱，命令将被拒绝。",
                "Bash commands run confined to the workspace via OS sandboxing (macOS sandbox-exec / Linux bubblewrap); if unsupported without Docker sandbox, execution is rejected.",
              )}
            </dd>
          </dl>
        </ModuleBlock>
      )}
      {docker && !ready && (
        <p role="alert" className="break-words text-destructive">
          {t("Docker 沙箱不可用", "Docker sandbox unavailable")} {docker.error}
        </p>
      )}
      {docker && ready && (
        <ModuleBlock title={t("容器状态", "Container")}>
          <p className="break-all text-muted-foreground">
            {[container?.image || docker.image, container?.network || docker.network].filter(Boolean).join(" · ")}
          </p>
          <div className="flex flex-wrap items-center gap-2">
            {container ? (
              <>
                <code className="break-all">{container.name || container.short_id || container.container_id}</code>
                <Badge variant="outline">{container.state}</Badge>
              </>
            ) : (
              <span>{t("本任务尚未创建容器", "No container for this task yet")}</span>
            )}
            <div className="ml-auto flex flex-wrap gap-2">
              {running ? (
                <Button size="sm" variant="secondary" disabled={busy} onClick={() => runAction("stop")}>
                  {t("停止", "Stop")}
                </Button>
              ) : (
                <Button size="sm" disabled={busy} onClick={() => runAction("start")}>
                  {t("启动容器", "Start container")}
                </Button>
              )}
              {container && (
                <>
                  <Button size="sm" variant="outline" disabled={busy} onClick={() => runAction("reset")}>
                    {t("重建", "Rebuild")}
                  </Button>
                  <Button size="sm" variant="destructive" disabled={busy} onClick={() => runAction("remove")}>
                    {t("移除", "Remove")}
                  </Button>
                </>
              )}
            </div>
          </div>
        </ModuleBlock>
      )}
    </section>
  );
}
