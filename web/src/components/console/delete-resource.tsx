"use client";

import { useEffect, useState } from "react";

import Link from "next/link";

import { Trash2 } from "lucide-react";

import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { useLocale } from "@/lib/locale";
import {
  type DeletionBlocker,
  deleteExploration,
  deleteProject,
  deleteWorkbenchExecution,
  type Exploration,
  type ProjectSummary,
  projectDeletionBlockers,
  RuntimeAPIError,
} from "@/lib/runtime-api";

import { useConsoleContext } from "./console-shell";

type Target = { project: ProjectSummary; task?: never } | { task: Exploration; project?: never; onDeleted: () => void };

export function DeleteResource(props: Target & { compact?: boolean }) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const { removeProject } = useConsoleContext();
  const { task, project, compact } = props;
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const label = project ? t("删除领域", "Delete domain") : t("删除任务", "Delete task");
  const target = project ? project.name : `#${task.id}`;
  const [blockers, setBlockers] = useState<DeletionBlocker[] | null>(null);
  const [checkFailed, setCheckFailed] = useState(false);
  const running = task?.status === "open";
  const stopFirst = t("任务正在进行中，请先停止任务。", "Stop this running task before deleting it.");
  const checking = !!project && blockers === null && !checkFailed;
  const blocked = running || !!blockers?.length;
  const projectId = project?.id;
  useEffect(() => {
    if (!open || !projectId) return;
    const controller = new AbortController();
    const { signal } = controller;
    void projectDeletionBlockers(projectId, signal)
      .then(({ items }) => {
        if (!signal.aborted) setBlockers(items);
      })
      .catch(() => {
        if (!signal.aborted) setCheckFailed(true);
      });
    return () => controller.abort();
  }, [open, projectId]);

  function description() {
    if (checking) return t("正在检查领域中的任务…", "Checking tasks in this domain…");
    if (checkFailed) return t("无法检查任务状态，请关闭后重试。", "Could not check task status. Close and try again.");
    if (blocked) {
      return project
        ? t(
            "该领域有进行中的任务，请先手动终止以下任务，再删除领域。",
            "Stop the following tasks before deleting this domain.",
          )
        : stopFirst;
    }
    return project
      ? t(
          "将永久删除该领域的任务、会话、文件、成果、记忆、凭据、领域配置和仅授权给此领域的 MCP 服务。此操作无法撤销。",
          "All tasks, chats, files, artifacts, memory, credentials, settings and domain-exclusive MCP services will be permanently deleted. This cannot be undone.",
        )
      : t(
          "将永久删除执行记录、会话和工作区文件。已发布的领域成果和领域记忆会保留。此操作无法撤销。",
          "This permanently deletes the task’s history, chats and workspace files. Published artifacts and domain memory will remain. This cannot be undone.",
        );
  }

  async function remove() {
    if (busy || blocked || checking || checkFailed) return;
    setBusy(true);
    setError("");
    try {
      const result = project ? await deleteProject(project) : await deleteExploration(task.id);
      if (result.cleanup_failed)
        window.alert(
          t(
            "记录已删除，但部分文件清理失败，请检查服务日志。",
            "Records deleted. Some files could not be removed. Check the server logs.",
          ),
        );
    } catch (e) {
      if (e instanceof RuntimeAPIError && e.code === "task_running") {
        setBlockers(e.blockers ?? []);
        setBusy(false);
        return;
      }
      if (!(e instanceof RuntimeAPIError && e.status === 404 && e.code === "not_found")) {
        setError(
          e instanceof RuntimeAPIError && e.status === 412
            ? t("领域信息已变更，请刷新后再确认。", "Domain details changed. Refresh before confirming.")
            : t("删除失败，请稍后重试。", "Could not delete. Please try again."),
        );
        setBusy(false);
        return;
      }
    }
    setOpen(false);
    if (props.project) removeProject(props.project.id);
    else props.onDeleted();
  }
  return (
    <AlertDialog
      open={open}
      onOpenChange={(value) => {
        if (!busy) {
          setOpen(value);
          setCheckFailed(false);
          setBlockers(null);
          setError("");
        }
      }}
    >
      <AlertDialogTrigger asChild>
        <Button
          type="button"
          size={compact ? "icon-sm" : "sm"}
          variant={compact ? "ghost" : "destructive"}
          className="text-destructive disabled:pointer-events-auto disabled:cursor-not-allowed"
          disabled={running}
          title={running ? stopFirst : label}
          aria-description={running ? stopFirst : undefined}
          aria-label={compact ? `${label} ${target}` : label}
        >
          <Trash2 />
          {!compact && label}
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle className="wrap-anywhere">
            {project
              ? t(`删除领域「${target}」？`, `Delete domain “${target}”?`)
              : t(`删除任务 ${target}？`, `Delete task ${target}?`)}
          </AlertDialogTitle>
          <p className="line-clamp-3 wrap-anywhere text-sm">{project ? `#${project.id}` : task.goal}</p>
          <AlertDialogDescription>{description()}</AlertDialogDescription>
        </AlertDialogHeader>
        {project && blocked && (
          <ul className="max-h-[40vh] space-y-2 overflow-y-auto text-sm">
            {blockers?.map(({ task_id, run_id }) => (
              <li key={`${task_id}-${run_id ?? 0}`}>
                {run_id ? (
                  t(`旧版任务 #${task_id} · 运行 #${run_id}`, `Legacy task #${task_id} · Run #${run_id}`)
                ) : (
                  <Link className="text-primary underline" href={`/tasks/?project=${project.id}&id=${task_id}`}>
                    {t(`查看任务 #${task_id}`, `View task #${task_id}`)}
                  </Link>
                )}
              </li>
            ))}
          </ul>
        )}
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>{t("取消", "Cancel")}</AlertDialogCancel>
          {!blocked && !checkFailed && !checking && (
            <Button variant="destructive" disabled={busy} onClick={() => void remove()}>
              {busy ? t("正在删除…", "Deleting…") : t("确认删除", "Confirm deletion")}
            </Button>
          )}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

export function DeleteExecution({
  project,
  taskKey,
  executionKey,
  label,
  running,
  compact,
  onDeleted,
}: {
  project: string;
  taskKey: string;
  executionKey: string;
  label: string;
  running?: boolean;
  compact?: boolean;
  onDeleted: () => void;
}) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const stopFirst = t("任务正在进行中，请先停止任务。", "Stop this running task before deleting it.");
  async function remove() {
    if (busy || running) return;
    setBusy(true);
    setError("");
    try {
      const result = await deleteWorkbenchExecution(project, taskKey, executionKey);
      if (result.cleanup_failed)
        window.alert(
          t(
            "记录已删除，但部分文件清理失败，请检查服务日志。",
            "Records deleted. Some files could not be removed. Check the server logs.",
          ),
        );
    } catch (e) {
      if (!(e instanceof RuntimeAPIError && e.status === 404 && e.code === "not_found")) {
        setError(t("删除失败，请稍后重试。", "Could not delete. Please try again."));
        setBusy(false);
        return;
      }
    }
    setOpen(false);
    onDeleted();
  }
  return (
    <AlertDialog
      open={open}
      onOpenChange={(value) => {
        if (!busy) {
          setOpen(value);
          setError("");
        }
      }}
    >
      <AlertDialogTrigger asChild>
        <Button
          type="button"
          size={compact ? "icon-sm" : "sm"}
          variant={compact ? "ghost" : "destructive"}
          className="text-destructive disabled:pointer-events-auto disabled:cursor-not-allowed"
          disabled={!!running}
          title={running ? stopFirst : t("删除任务", "Delete task")}
          aria-label={`${t("删除任务", "Delete task")} ${label}`}
        >
          <Trash2 />
          {!compact && t("删除任务", "Delete task")}
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle className="wrap-anywhere">
            {t(`删除任务 ${label}？`, `Delete task ${label}?`)}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {running
              ? stopFirst
              : t(
                  "将永久删除该轮执行记录、会话和工作区文件。已发布的领域成果和领域记忆会保留。此操作无法撤销。",
                  "This permanently deletes this run’s history, chats and workspace files. Published artifacts and domain memory will remain. This cannot be undone.",
                )}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>{t("取消", "Cancel")}</AlertDialogCancel>
          {!running && (
            <Button variant="destructive" disabled={busy} onClick={() => void remove()}>
              {busy ? t("正在删除…", "Deleting…") : t("确认删除", "Confirm deletion")}
            </Button>
          )}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
