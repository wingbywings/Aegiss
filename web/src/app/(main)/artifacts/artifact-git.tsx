"use client";

import { useCallback, useEffect, useState } from "react";

import { Download, GitBranch, RefreshCw } from "lucide-react";

import { ModuleCard } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import {
  type Exploration,
  listExplorations,
  listWorkspaceFiles,
  RuntimeAPIError,
  runtimeFetch,
  runtimeMutate,
  type WorkspaceFileList,
} from "@/lib/runtime-api";

type GitEvent = {
  seq: number;
  artifact_id: number;
  op: string;
  name: string;
  path: string;
  version: number;
  at: string;
  oid: string;
  excluded?: string | boolean;
  withdrawn?: boolean;
  tagged?: boolean;
};
type Proposal = {
  id: number;
  task: number;
  name: string;
  path: string;
  digest: string;
  base: string;
  branch: string;
  state: string;
  created_at: string;
};
type Timeline = { head: string; events: GitEvent[]; proposals: Proposal[] };
type Report = { head: string; events: number; excluded: number; pending: number };
type Change = { title: string; detail: string; action: string; body?: Record<string, unknown>; diff?: string };

function short(oid: string) {
  return oid.slice(0, 10) || "—";
}
function label(item: GitEvent) {
  return item.path || item.name || `#${item.artifact_id}`;
}

export function ArtifactGit({ project, onChanged }: { project: string; onChanged: () => void }) {
  const { locale } = useLocale();
  const zh = locale === "zh";
  const t = (cn: string, en: string) => (zh ? cn : en);
  const root = `/api/v1/projects/${encodeURIComponent(project)}/git`;
  const [view, setView] = useState<"tree" | "history" | "proposals">("tree");
  const [cursors, setCursors] = useState<number[]>([]);
  const before = cursors.at(-1);
  const [reload, setReload] = useState(0);
  const [data, setData] = useState<Timeline>();
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const [from, setFrom] = useState<GitEvent>();
  const [change, setChange] = useState<Change>();
  const [report, setReport] = useState<Report>();
  const [task, setTask] = useState("");
  const [path, setPath] = useState("");
  const [name, setName] = useState("");

  const [tasks, setTasks] = useState<Exploration[]>([]);
  const [files, setFiles] = useState<WorkspaceFileList>();
  const [pickerError, setPickerError] = useState(false);
  const [folderRequest, setFolderRequest] = useState({ path: "" });
  const folder = folderRequest.path;
  const picking = view === "proposals";
  useEffect(() => {
    if (!picking) return;
    let active = true;
    setPickerError(false);
    setFiles(undefined);
    if (!task) {
      setTasks([]);
      listExplorations(project)
        .then((rows) => {
          if (active) setTasks(rows);
        })
        .catch(() => {
          if (active) setPickerError(true);
        });
    } else {
      listWorkspaceFiles("exploration", Number(task), folderRequest.path)
        .then((list) => {
          if (active) setFiles(list);
        })
        .catch(() => {
          if (active) setPickerError(true);
        });
    }
    return () => {
      active = false;
    };
  }, [project, task, folderRequest, picking]);
  const entries = (files?.entries ?? []).filter(
    (f) => !f.name.startsWith(".") && (f.is_dir || f.size <= 8 * 1024 * 1024),
  );
  function browse(dir: string) {
    setFolderRequest({ path: dir });
    setFiles(undefined);
    setName("");
    setPath("");
  }

  const refresh = useCallback(() => {
    setCursors([]);
    setReload((n) => n + 1);
    setFrom(undefined);
  }, []);
  const showError = useCallback(
    (err: unknown) => {
      if (err instanceof RuntimeAPIError && err.status === 422) {
        setError(
          zh
            ? "请重新选择文件并核对成果名称。敏感文件、链接或超限文件不能提交。"
            : "Reselect the file and check its name. Sensitive or oversized files are excluded.",
        );
      } else if (err instanceof RuntimeAPIError && err.status === 409) {
        setError(
          zh
            ? "版本已发生变化。请核对最新内容后重新操作。"
            : "Version conflict. Review the latest snapshot before retrying.",
        );
        setChange(undefined);
        refresh();
      } else setError(err instanceof Error ? err.message : String(err));
    },
    [zh, refresh],
  );
  // biome-ignore lint/correctness/useExhaustiveDependencies: Explicit reload invalidates the same URL after writes.
  useEffect(() => {
    const controller = new AbortController();
    setData(undefined);
    const endpoint = view === "tree" ? "tree" : "history";
    runtimeFetch<Timeline>(`${root}/${endpoint}${before ? `?before=${before}` : ""}`, {
      signal: controller.signal,
      cache: "no-store",
    })
      .then((value) => {
        if (!controller.signal.aborted) setData(value);
      })
      .catch((err) => {
        if (!controller.signal.aborted) setError(err instanceof Error ? err.message : String(err));
      });
    return () => controller.abort();
  }, [root, view, before, reload]);

  async function submit(action: string, body?: Record<string, unknown>) {
    if (busy) return;
    setBusy(true);
    setError("");
    setMessage("");
    try {
      const result = await runtimeMutate<Report | { pending?: boolean }>(`${root}/${action}`, body);
      if (result && "events" in result) setReport(result);
      else setReport(undefined);
      if (action === "proposals") {
        setName("");
        setPath("");
        browse(folder);

        setView("proposals");
      }
      let notice = t("操作完成", "Done");
      if (action === "tag") notice = t("已固定版本标签 version-", "Pinned version-") + body?.seq;
      if (result?.pending === true)
        notice = t(
          "已保存，Git 同步待处理。请使用校验查看进度。",
          "Saved. Git sync is pending. Verify commits to check progress.",
        );
      setMessage(notice);
      setChange(undefined);
      refresh();
      if (action === "restore" || action.endsWith("/merge")) onChanged();
    } catch (err) {
      showError(err);
    } finally {
      setBusy(false);
    }
  }
  async function compare(query: string, title: string, review?: Change) {
    if (busy) return;
    setBusy(true);
    setError("");
    setMessage("");
    try {
      const result = await runtimeFetch<{ diff: string }>(`${root}/diff?${query}`, { cache: "no-store" });
      setChange({ action: "", detail: "", ...review, title, diff: result.diff });
    } catch (err) {
      showError(err);
    } finally {
      setBusy(false);
    }
  }
  const events = data?.events ?? [];
  const proposals = data?.proposals ?? [];
  const pending = (p: Proposal) => p.state === "pending";
  const states: Record<string, string> = {
    pending: t("待审核", "Pending"),
    merged: t("已合并", "Merged"),
    rejected: t("已拒绝", "Rejected"),
  };
  const last = events.at(-1)?.seq;
  const head = data?.head ?? "";
  const operations: Record<string, string> = {
    publish: t("发布", "Published"),
    meta: t("编辑", "Edited"),
    withdraw: t("撤回", "Withdrawn"),
    restore: t("恢复", "Restored"),
  };
  const reviewBody = (p: Proposal) => ({ expected_main: head, expected_branch: p.branch });
  return (
    <ModuleCard
      tone="slate"
      title={t("成果版本库", "Artifact repository")}
      icon={<GitBranch className="size-4" />}
      actions={
        <div className="flex flex-wrap items-center gap-2">
          <code className="text-xs" title={head}>
            main · {short(head)}
          </code>
          <Button
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => {
              setError("");
              refresh();
            }}
            aria-label={t("刷新", "Refresh")}
          >
            <RefreshCw className="size-3.5" />
          </Button>
          {head && (
            <Button size="sm" variant="outline" asChild>
              <a href={`${root}/export`} download>
                <Download className="size-3.5" />
                {t("下载主分支与标签", "Download main and tags")}
              </a>
            </Button>
          )}
        </div>
      }
    >
      <div className="flex flex-wrap items-center gap-1">
        {(["tree", "history", "proposals"] as const).map((tab, index) => (
          <Button
            key={tab}
            size="sm"
            disabled={busy}
            aria-pressed={view === tab}
            variant={view === tab ? "default" : "outline"}
            onClick={() => {
              setView(tab);
              setError("");
              setMessage("");
              refresh();
            }}
          >
            {[t("目录", "Files"), t("历史", "History"), t("提议审核", "Proposals")][index]}
          </Button>
        ))}
      </div>
      {error && (
        <p role="alert" className="break-words text-destructive">
          {error}
        </p>
      )}
      {message && (
        <p role="status" className="text-muted-foreground">
          {message}
        </p>
      )}
      {view === "proposals" && (
        <form
          className="flex flex-wrap gap-2"
          onSubmit={(ev) => {
            ev.preventDefault();
            void submit("proposals", { task: Number(task), path, name: name.trim() });
          }}
        >
          <label className="grid min-w-0 flex-1 basis-60 gap-1">
            {t("来源任务", "Source task")}
            <select
              required
              className="h-9 min-w-0 rounded-md border bg-background px-2"
              disabled={busy}
              value={task}
              onChange={(e) => {
                setTask(e.target.value);
                browse("");
              }}
            >
              <option value="">
                {tasks.length ? t("选择任务", "Choose task") : t("暂无可选任务", "No available tasks")}
              </option>
              {tasks.map((x) => (
                <option key={x.id} value={x.id}>
                  #{x.id} · {x.goal || x.description}
                </option>
              ))}
            </select>
          </label>
          {task && (
            <div className="grid min-w-0 basis-full gap-2">
              <div className="flex items-center gap-2">
                {folder && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={busy}
                    onClick={() => browse(folder.split("/").slice(0, -1).join("/"))}
                  >
                    {t("上一级", "Up")}
                  </Button>
                )}
                <span className="break-all text-xs">
                  {t("任务工作区", "Workspace")} / {folder}
                </span>
              </div>
              <div className="max-h-48 overflow-auto rounded-md border p-1">
                {!pickerError && !files && t("正在读取文件…", "Loading files…")}
                {files &&
                  !entries.length &&
                  t(
                    "此目录没有可选文件，请先在任务中生成文件。",
                    "No eligible files. Create a file in the task first.",
                  )}
                {entries.map((f) => (
                  <button
                    type="button"
                    key={f.path}
                    disabled={busy}
                    aria-pressed={!f.is_dir && path === f.path}
                    className="block w-full rounded px-3 py-2 text-left break-all hover:bg-muted aria-pressed:bg-primary/10 aria-pressed:font-semibold"
                    onClick={() => {
                      if (f.is_dir) {
                        browse(f.path);
                        return;
                      }
                      setPath(f.path);
                      setName(f.name);
                    }}
                  >
                    {f.is_dir ? "📁 " : path === f.path ? "✓ " : ""}
                    {f.name}
                  </button>
                ))}
              </div>
            </div>
          )}
          {pickerError && <span role="alert">{t("读取失败", "Failed to load")}</span>}
          <Button
            type="button"
            variant="outline"
            disabled={busy}
            onClick={() => {
              browse(folder);
            }}
          >
            {t("刷新列表", "Refresh list")}
          </Button>
          <label htmlFor="proposal-name" className="grid basis-full gap-1">
            {t("成果名称（自动填写，可修改）", "Artifact name (editable)")}
            <Input
              className="min-w-36 flex-1"
              required
              id="proposal-name"
              maxLength={256}
              placeholder={t("成果名称", "Artifact name")}
              aria-label={t("成果名称", "Artifact name")}
              disabled={!path || busy}
              value={name}
              onChange={(ev) => setName(ev.target.value)}
            />
          </label>
          <Button
            size="sm"
            type="submit"
            disabled={
              busy ||
              !files ||
              !entries.some((f) => !f.is_dir && f.path === path) ||
              !data ||
              !name.trim() ||
              !path.trim() ||
              !Number.isSafeInteger(Number(task)) ||
              Number(task) < 1
            }
          >
            {t("创建提议", "Create proposal")}
          </Button>
        </form>
      )}
      {!data && !error && <p role="status">{t("加载中…", "Loading…")}</p>}
      {data && view === "proposals" && (
        <div className="divide-y">
          {!proposals.length && <p className="py-3 text-muted-foreground">{t("暂无提议", "No proposals")}</p>}
          {proposals.map((p) => {
            const stale = (p.base || "") !== head;
            const details = `${t("任务 ", "Task ") + p.task} · ${p.path} · ${short(p.base)} → ${short(p.branch)}`;
            return (
              <div key={p.id} className="flex flex-wrap items-center gap-2 py-3">
                <div className="min-w-0 flex-1 basis-60 break-all">
                  <strong>{p.name || p.path}</strong> <Badge variant="secondary">{states[p.state] || p.state}</Badge>
                  <p className="text-muted-foreground text-xs">
                    {details} · {new Date(p.created_at).toLocaleString(locale)}
                  </p>
                  <p className="font-mono text-xs" title={p.digest}>
                    task-{p.task}-{p.id} · {short(p.digest)}
                  </p>
                  <a className="text-xs underline" href={root + "/proposals/" + p.id + "/snapshot"} download>
                    {t("下载审核快照", "Download for review")}
                  </a>
                  {stale && pending(p) && (
                    <p className="text-amber-700 dark:text-amber-400">
                      {t(
                        "主分支已更新，请基于最新版本重新提议。",
                        "Main has advanced. Create a proposal against the latest version.",
                      )}
                    </p>
                  )}
                </div>
                {pending(p) && (
                  <Button
                    disabled={busy}
                    size="sm"
                    variant="outline"
                    onClick={() =>
                      setChange({
                        title: t("拒绝提议", "Reject proposal"),
                        detail: details,
                        action: `proposals/${p.id}/reject`,
                        body: reviewBody(p),
                      })
                    }
                  >
                    {t("拒绝", "Reject")}
                  </Button>
                )}
                <Button
                  size="sm"
                  disabled={busy}
                  onClick={() =>
                    compare(`proposal=${p.id}`, p.name || p.path, {
                      title: p.name,
                      detail: details,
                      action: pending(p) && !stale ? `proposals/${p.id}/merge` : "",
                      body: reviewBody(p),
                    })
                  }
                >
                  {t("查看差异", "Review diff")}
                </Button>
              </div>
            );
          })}
        </div>
      )}

      {view !== "proposals" && data && (
        <>
          {from && (
            <div className="flex items-center justify-between gap-2 rounded-md bg-muted p-2 text-sm">
              <span className="break-all">
                {t("比较起点", "Compare from")} #{from.seq} · {label(from)} · v{from.version}
              </span>
              <Button variant="ghost" size="sm" onClick={() => setFrom(undefined)}>
                {t("取消", "Cancel")}
              </Button>
            </div>
          )}
          <div className="divide-y">
            {!events.length && (
              <p className="py-3 text-muted-foreground">
                {view === "tree"
                  ? t("暂无已发布版本", "No active versions")
                  : t("本页暂无历史记录", "No events on this page")}
              </p>
            )}
            {events.map((item) => {
              const unavailable = Boolean(item.excluded || item.withdrawn || item.op === "withdraw");
              const title = `#${item.seq} · ${label(item)} · v${item.version}`;
              return (
                <div key={item.seq} className="flex flex-wrap items-center gap-2 py-3">
                  <div className="min-w-0 flex-1 basis-64 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="break-all font-medium">{label(item)}</span>
                      <Badge variant="outline">v{item.version}</Badge>
                      {item.tagged && <Badge>version-{item.seq}</Badge>}
                      {item.excluded === "pending" && <Badge variant="secondary">{t("待同步", "Pending sync")}</Badge>}
                      {item.excluded && item.excluded !== "pending" && (
                        <Badge variant="secondary">{t("仅清单", "Manifest only")}</Badge>
                      )}
                      {item.withdrawn && item.op !== "withdraw" && (
                        <Badge variant="secondary">{t("已撤回", "Withdrawn")}</Badge>
                      )}
                    </div>
                    <p className="text-muted-foreground text-xs" title={item.oid}>
                      #{item.seq} · {operations[item.op] || item.op} · {short(item.oid)} ·{" "}
                      {new Date(item.at).toLocaleString(locale)}
                    </p>
                  </div>
                  {!unavailable && (
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={busy || from?.artifact_id === item.artifact_id}
                      onClick={() =>
                        from
                          ? compare(
                              `from=${from.artifact_id}&to=${item.artifact_id}`,
                              `${label(from)} → ${label(item)}`,
                            )
                          : setFrom(item)
                      }
                    >
                      {from ? t("与此版本比较", "Compare to this") : t("选为比较起点", "Compare from")}
                    </Button>
                  )}
                  {view === "history" && !unavailable && (
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={busy || !head}
                      onClick={() =>
                        setChange({
                          title: t("恢复为新版本", "Restore as a new version"),
                          detail: `${title} · main ${short(head)}`,
                          action: "restore",
                          body: { artifact_id: item.artifact_id, expected_main: head },
                        })
                      }
                    >
                      {t("恢复", "Restore")}
                    </Button>
                  )}
                  {!item.tagged && !unavailable && !item.excluded && item.oid && (
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={busy}
                      onClick={() =>
                        setChange({
                          title: t("固定版本标签", "Pin a version tag"),
                          detail: `version-${item.seq} → ${short(item.oid)} · ${title}`,
                          action: "tag",
                          body: { seq: item.seq },
                        })
                      }
                    >
                      {t("打标签", "Tag")}
                    </Button>
                  )}
                </div>
              );
            })}
          </div>
          <div className="flex gap-2">
            {before && (
              <Button size="sm" disabled={busy} variant="outline" onClick={() => setCursors((old) => old.slice(0, -1))}>
                {t("上一页", "Previous")}
              </Button>
            )}
            {last && events.length === 100 && last !== before && (
              <Button size="sm" disabled={busy} variant="outline" onClick={() => setCursors((old) => [...old, last])}>
                {t("更早记录", "Older entries")}
              </Button>
            )}
          </div>
        </>
      )}
      <details className="border-t pt-3">
        <summary className="cursor-pointer font-medium">{t("迁移与校验", "Migration and verification")}</summary>
        <div className="mt-3 flex flex-wrap gap-2">
          <Button variant="outline" size="sm" disabled={busy} onClick={() => submit("migrate/dry-run")}>
            {t("预检", "Dry run")}
          </Button>
          <Button
            variant="outline"
            size="sm"
            disabled={busy}
            onClick={() =>
              setChange({
                title: t("执行迁移", "Apply migration"),
                detail: t(
                  "将历史发布事件写入本领域的 Git 主分支。敏感文件仅保留清单。",
                  "Write historical events to this domain’s main branch. Sensitive files keep only a manifest.",
                ),
                action: "migrate/apply",
              })
            }
          >
            {t("执行迁移", "Apply migration")}
          </Button>
          <Button variant="outline" size="sm" disabled={busy} onClick={() => submit("migrate/verify")}>
            {t("校验提交", "Verify commits")}
          </Button>
        </div>
        {report && (
          <p role="status" className="mt-2 text-muted-foreground">
            main {short(report.head)} · {t("事件", "Events")} {report.events} · {t("排除", "Excluded")}{" "}
            {report.excluded} · {t("待处理", "Pending")} {report.pending}
          </p>
        )}
      </details>
      <Dialog
        open={!!change}
        onOpenChange={(open) => {
          if (!busy && !open) {
            setChange(undefined);
            setError("");
          }
        }}
      >
        {change && (
          <DialogContent className="sm:max-w-3xl">
            <DialogHeader>
              <DialogTitle className="break-all">{change.title}</DialogTitle>
              <DialogDescription className="break-all">
                {change.detail || t("版本差异", "Version diff")}
              </DialogDescription>
            </DialogHeader>
            {change.diff !== undefined && (
              <pre className="max-h-[55vh] min-w-0 overflow-auto rounded-lg bg-muted p-3 font-mono text-xs">
                {change.diff || t("没有文本差异", "No text differences")}
              </pre>
            )}
            {error && (
              <p role="alert" className="break-all text-destructive">
                {error}
              </p>
            )}
            <DialogFooter>
              <Button
                variant="outline"
                disabled={busy}
                onClick={() => {
                  setError("");
                  setChange(undefined);
                }}
              >
                {t("关闭", "Close")}
              </Button>
              {change.action && (
                <Button disabled={busy} onClick={() => submit(change.action, change.body)}>
                  {change.action.endsWith("/merge") ? t("合并提议", "Merge proposal") : t("确认", "Confirm")}
                </Button>
              )}
            </DialogFooter>
          </DialogContent>
        )}
      </Dialog>
    </ModuleCard>
  );
}
