"use client";

import { useCallback, useEffect, useEffectEvent, useRef, useState } from "react";

import { Download, FileText, Folder, FolderUp, Pin, Plus, RefreshCw, Save, Search, Trash2 } from "lucide-react";

import { ListPager, moduleToneClass, usePagedItems } from "@/components/console/detail-layout";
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
import { Textarea } from "@/components/ui/textarea";
import { isMarkdownFile, tableRows, viewerType } from "@/lib/file-preview";
import { useLocale } from "@/lib/locale";
import {
  deleteWorkspaceFile,
  type Exploration,
  getWorkspaceFileContent,
  listWorkspaceFiles,
  runtimeFetch,
  runtimeMutate,
  saveWorkspaceFileContent,
  type WorkspaceFileContent,
  type WorkspaceFileEntry,
  type WorkspaceFileMode,
  workspaceFileDownloadUrl,
} from "@/lib/runtime-api";
import { cn } from "@/lib/utils";

import { PublishArtifact, WorkspaceArtifactPicker } from "./domain-library";
import { MarkdownFileView } from "./markdown-file-view";
import { MaterialUpload } from "./material-upload";
import { TaskUpload } from "./task-attachments";

function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / (1024 * 1024)).toFixed(2)} MB`;
}

export function WorkspaceFileExplorer({
  mode,
  project,
  targetId,
  task,
  imports,
  onImported,
  onFilesChanged,
}: {
  mode: WorkspaceFileMode;
  project: string;
  targetId: number;
  task?: Exploration;
  imports?: number;
  onImported?: () => void;
  onFilesChanged?: () => void;
}) {
  const taskStatus = task?.status;
  const revision = task?.revision;
  const [receipt, setReceipt] = useState("");
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);

  const pinURL = project ? "/api/v1/projects/" + project + "/transfer-pins" : "";
  type TransferPin = { scope: WorkspaceFileMode; owner: number; path: string };
  const [pins, setPins] = useState<TransferPin[]>([]);
  const [savingPin, setSavingPin] = useState(false);
  useEffect(() => {
    if (!pinURL) return;
    const ctrl = new AbortController();
    runtimeFetch<TransferPin[]>(pinURL, { signal: ctrl.signal })
      .then((items) => {
        if (!ctrl.signal.aborted) setPins(items);
      })
      .catch(() => {
        if (!ctrl.signal.aborted) setError(locale === "zh" ? "无法读取迁移标记" : "Could not load transfer pins");
      });
    return () => ctrl.abort();
  }, [pinURL, locale]);
  function pinned(path: string) {
    return pins.some((p) => p.scope === mode && p.owner === targetId && p.path === path);
  }
  async function togglePin(path: string) {
    setSavingPin(true);
    setError("");
    try {
      const keep = !pinned(path);
      setPins(await runtimeMutate<TransferPin[]>(pinURL, { pin: { scope: mode, owner: targetId, path }, keep }, "PUT"));
      setStatusMsg(
        keep
          ? t(
              "已标记为迁移时保留，受保护内容仍会排除。",
              "Marked for transfer. Protected content will still be excluded.",
            )
          : t("已取消迁移标记。", "Transfer pin removed."),
      );
    } catch {
      setError(
        t(
          "无法保存迁移标记，请检查文件是否受保护。",
          "Could not save transfer pin. Check whether the file is protected.",
        ),
      );
    } finally {
      setSavingPin(false);
    }
  }

  const [curDir, setCurDir] = useState("");
  const [searchQuery, setSearchQuery] = useState("");
  const [rootExists, setRootExists] = useState(true);
  const [entries, setEntries] = useState<WorkspaceFileEntry[]>([]);
  const pagedEntries = usePagedItems(entries, `${curDir}|${searchQuery}|${entries.length}`);
  const [selectedPath, setSelectedPath] = useState("");
  const [fileData, setFileData] = useState<WorkspaceFileContent | null>(null);
  const [draftText, setDraftText] = useState("");
  const [tableMode, setTableMode] = useState(false);
  const [newFilePath, setNewFilePath] = useState("");
  const [creating, setCreating] = useState(false);
  const [binaryMime, setBinaryMime] = useState("");
  const [binaryUrl, setBinaryUrl] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [statusMsg, setStatusMsg] = useState("");

  const dirty = fileData && !fileData.is_binary ? draftText !== fileData.content : false;

  const loadDir = useCallback(
    async (dir: string, q: string) => {
      if (!targetId) return;
      setError("");
      try {
        const res = await listWorkspaceFiles(mode, targetId, dir, q);
        setRootExists(res.root_exists);
        setEntries(res.entries ?? []);
      } catch (err) {
        setError(err instanceof Error ? err.message : String(err));
      }
    },
    [mode, targetId],
  );

  useEffect(() => {
    setCurDir("");
    setReceipt("");
    setSelectedPath("");
    setFileData(null);
    setDraftText("");
    setStatusMsg("");
    void loadDir("", "");
  }, [loadDir]);

  // A task revision can add files while the editor contains unsaved text.
  const lastImport = useRef(imports);
  const lastRevision = useRef(revision);
  const refreshDirectory = useEffectEvent(() => void loadDir(curDir, searchQuery));
  useEffect(() => {
    if (lastImport.current !== imports) {
      lastImport.current = imports;
      setCurDir("");
      setSearchQuery("");
      void loadDir("", "");
    } else if (lastRevision.current !== revision) refreshDirectory();
    lastRevision.current = revision;
  }, [revision, imports, loadDir]);

  useEffect(() => {
    return () => {
      if (binaryUrl) URL.revokeObjectURL(binaryUrl);
    };
  }, [binaryUrl]);

  async function openEntry(entry: WorkspaceFileEntry) {
    if (entry.is_dir) {
      setSearchQuery("");
      setCurDir(entry.path);
      await loadDir(entry.path, "");
      return;
    }
    setBusy(true);
    setError("");
    setStatusMsg("");
    setTableMode(false);
    if (binaryUrl) {
      URL.revokeObjectURL(binaryUrl);
      setBinaryUrl("");
      setBinaryMime("");
    }
    try {
      const res = await getWorkspaceFileContent(mode, targetId, entry.path);
      setSelectedPath(res.path);
      setFileData(res);
      setDraftText(res.content ?? "");
      if (res.is_binary && !/\.(docx|xlsx)$/i.test(res.path)) {
        const dl = workspaceFileDownloadUrl(mode, targetId, res.path);
        const resp = await fetch(dl, { credentials: "same-origin" });
        if (resp.ok) {
          const buf = new Uint8Array(await resp.arrayBuffer());
          const vt = viewerType(buf, res.path);
          if (vt) {
            setBinaryMime(vt);
            setBinaryUrl(URL.createObjectURL(new Blob([buf], { type: vt })));
          }
        }
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleSave() {
    if (!selectedPath || !fileData || fileData.is_binary) return;
    setBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const saved = await saveWorkspaceFileContent(mode, targetId, selectedPath, draftText);
      onFilesChanged?.();
      setFileData({ ...fileData, content: draftText, size: saved.size, truncated: false });
      setStatusMsg(t("已保存", "Saved"));
      await loadDir(curDir, searchQuery);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleCreateFile() {
    const trimmed = newFilePath.trim().replace(/^\/+/, "");
    if (!trimmed) return;
    const rel = curDir ? `${curDir}/${trimmed}` : trimmed;
    setBusy(true);
    setError("");
    try {
      await saveWorkspaceFileContent(mode, targetId, rel, "");
      onFilesChanged?.();
      setNewFilePath("");
      setCreating(false);
      await loadDir(curDir, "");
      const res = await getWorkspaceFileContent(mode, targetId, rel);
      setSelectedPath(res.path);
      setFileData(res);
      setDraftText(res.content ?? "");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleDelete(rel: string) {
    if (!rel) return;
    if (
      mode === "project" &&
      !confirm(
        t(
          "删除原稿？已发布的版本仍可读取。如需停止 Agent 访问，请先关闭参考开关。",
          "Delete the draft? Published versions remain readable. Disable sharing first to revoke access.",
        ),
      )
    )
      return;
    setBusy(true);
    setError("");
    try {
      await deleteWorkspaceFile(mode, targetId, rel);
      onFilesChanged?.();
      if (selectedPath === rel) {
        setSelectedPath("");
        setFileData(null);
        setDraftText("");
      }
      await loadDir(curDir, searchQuery);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  function goUp() {
    if (!curDir) return;
    const idx = curDir.lastIndexOf("/");
    const parent = idx > 0 ? curDir.slice(0, idx) : "";
    setCurDir(parent);
    void loadDir(parent, "");
  }

  const parts = curDir ? curDir.split("/") : [];
  const parsedTable =
    fileData && !fileData.is_binary && (selectedPath.endsWith(".csv") || selectedPath.endsWith(".tsv"))
      ? tableRows(draftText, selectedPath.endsWith(".tsv") ? "\t" : ",")
      : null;
  const markdown = fileData && !fileData.is_binary && isMarkdownFile(fileData.path);
  const editor = (
    <Textarea
      rows={16}
      value={draftText}
      readOnly={fileData?.truncated}
      onChange={(e) => {
        setDraftText(e.target.value);
        setStatusMsg("");
      }}
      className={
        markdown ? "max-h-[65dvh] min-h-64 font-mono text-sm leading-relaxed" : "font-mono text-xs leading-relaxed"
      }
    />
  );
  const textView = markdown ? (
    <MarkdownFileView path={fileData.path} text={draftText} partial={fileData.truncated}>
      {editor}
    </MarkdownFileView>
  ) : (
    editor
  );

  return (
    <div className="space-y-3 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border bg-muted/20 p-2">
        <div className="flex flex-wrap items-center gap-1 font-mono">
          <Button size="sm" variant="ghost" disabled={!curDir} onClick={goUp} title={t("上一级", "Parent")}>
            <FolderUp className="size-3.5" />
          </Button>
          <button
            type="button"
            className="rounded px-1.5 py-0.5 hover:bg-muted"
            onClick={() => {
              setCurDir("");
              setSearchQuery("");
              void loadDir("", "");
            }}
          >
            /
          </button>
          {parts.map((seg, i) => {
            const p = parts.slice(0, i + 1).join("/");
            return (
              <span key={p} className="flex items-center gap-1">
                <span className="text-muted-foreground">/</span>
                <button
                  type="button"
                  className="rounded px-1.5 py-0.5 hover:bg-muted"
                  onClick={() => {
                    setCurDir(p);
                    setSearchQuery("");
                    void loadDir(p, "");
                  }}
                >
                  {seg}
                </button>
              </span>
            );
          })}
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <div className="relative flex items-center">
            <Search className="pointer-events-none absolute left-2 size-3 text-muted-foreground" />
            <Input
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  void loadDir(curDir, searchQuery);
                }
              }}
              placeholder={t("搜索文件…", "Search files…")}
              className="h-7 w-40 pl-7 text-xs"
            />
          </div>
          {mode === "exploration" && task?.id === targetId && onImported && (
            <WorkspaceArtifactPicker
              key={targetId}
              current={task}
              project={project}
              onImported={(message) => {
                setReceipt(message);
                onImported();
              }}
            />
          )}
          <Button
            size="sm"
            variant="outline"
            onClick={() => {
              setError("");
              setCreating(true);
            }}
          >
            <Plus className="mr-1 size-3" />
            {t("新建文件", "New File")}
          </Button>
          <Button size="sm" variant="outline" onClick={() => void loadDir(curDir, searchQuery)}>
            <RefreshCw className="size-3.5" />
          </Button>
          <a
            href={workspaceFileDownloadUrl(mode, targetId, curDir)}
            className="inline-flex h-8 items-center gap-1 rounded-md border px-2.5 text-xs hover:bg-muted"
          >
            <Download className="size-3.5" />
            {curDir ? t("下载当前目录", "Download folder") : t("下载工作区", "Download workspace")}
          </a>
        </div>
      </div>

      {mode === "project" && (
        <MaterialUpload project={project} dir={curDir} refresh={() => void loadDir(curDir, searchQuery)} />
      )}

      {receipt && (
        <p role="status" className="wrap-anywhere text-sm">
          {receipt}
        </p>
      )}
      {mode === "exploration" && (taskStatus === "open" || taskStatus === "paused") && (
        <TaskUpload
          key={`${targetId}:${curDir}`}
          id={targetId}
          dir={curDir}
          paused={taskStatus === "paused"}
          refresh={() => {
            onFilesChanged?.();
            setSearchQuery("");
            void loadDir(curDir, "");
          }}
        />
      )}

      <Dialog
        open={creating}
        onOpenChange={(open) => {
          if (!open && !busy) {
            setCreating(false);
            setError("");
          }
        }}
      >
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t("新建文件", "New File")}</DialogTitle>
            <DialogDescription>
              {t("目标目录：", "Directory: ")}
              <span className="font-mono">{curDir ? `/${curDir}` : "/"}</span>
            </DialogDescription>
          </DialogHeader>
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault();
              void handleCreateFile();
            }}
          >
            <Input
              value={newFilePath}
              onChange={(e) => setNewFilePath(e.target.value)}
              placeholder={t("相对路径（例如 notes/report.md）", "Relative path (e.g. notes/report.md)")}
              className="font-mono text-xs"
              autoFocus
            />
            {error && <p className="rounded-lg bg-destructive/10 px-3 py-2 text-destructive text-xs">{error}</p>}
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                disabled={busy}
                onClick={() => {
                  setCreating(false);
                  setError("");
                }}
              >
                {t("取消", "Cancel")}
              </Button>
              <Button type="submit" disabled={busy || !newFilePath.trim()}>
                {t("创建", "Create")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {!creating && error && <p className="rounded-lg bg-destructive/10 px-3 py-2 text-destructive">{error}</p>}

      <div className="grid grid-cols-1 gap-3 lg:grid-cols-[260px_minmax(0,1fr)]">
        <div
          className={cn(
            "max-h-[420px] space-y-1 overflow-auto rounded-lg border p-2",
            mode === "conversation" ? moduleToneClass("indigo") : "bg-card",
          )}
        >
          {!rootExists ? (
            <p className="py-6 text-center text-muted-foreground">
              {mode === "conversation"
                ? t("会话工作区尚未生成，Agent 写入文件后将自动创建。", "Session workspace does not exist yet.")
                : t("工作区目录尚未生成，执行任务或新建文件后将自动创建。", "Workspace directory does not exist yet.")}
            </p>
          ) : entries.length === 0 ? (
            <p className="py-6 text-center text-muted-foreground">{t("目录为空", "Empty directory")}</p>
          ) : (
            pagedEntries.items.map((entry) => (
              <div
                key={entry.path}
                className={`flex items-center justify-between gap-1 rounded-md px-2 py-1.5 transition-colors ${
                  selectedPath === entry.path ? "bg-accent text-accent-foreground" : "hover:bg-muted/60"
                }`}
              >
                <button
                  type="button"
                  onClick={() => void openEntry(entry)}
                  className="flex min-w-0 flex-1 items-center gap-2 text-left"
                >
                  {entry.is_dir ? (
                    <Folder className="size-3.5 shrink-0 text-amber-500" />
                  ) : (
                    <FileText className="size-3.5 shrink-0 text-muted-foreground" />
                  )}
                  <span className="truncate font-mono">{searchQuery ? entry.path : entry.name}</span>
                </button>
                <div className="flex shrink-0 items-center gap-1">
                  {!entry.is_dir && (
                    <span className="text-[10px] text-muted-foreground">{formatBytes(entry.size)}</span>
                  )}
                  {pinURL && (
                    <button
                      type="button"
                      disabled={savingPin}
                      aria-pressed={pinned(entry.path)}
                      title={
                        pinned(entry.path)
                          ? t("取消迁移标记", "Remove transfer pin")
                          : t("迁移时保留", "Keep on migration")
                      }
                      aria-label={t("迁移时保留", "Keep on migration") + " " + entry.name}
                      className={cn(
                        "rounded p-1 text-muted-foreground hover:text-foreground",
                        pinned(entry.path) && "bg-primary/10 text-primary",
                      )}
                      onClick={() => void togglePin(entry.path)}
                    >
                      <Pin className="size-3" fill={pinned(entry.path) ? "currentColor" : "none"} />
                    </button>
                  )}
                  <a
                    href={workspaceFileDownloadUrl(mode, targetId, entry.path)}
                    title={entry.is_dir ? t("下载目录", "Download folder") : t("下载", "Download")}
                    className="rounded p-1 text-muted-foreground hover:text-foreground"
                    onClick={(e) => e.stopPropagation()}
                  >
                    <Download className="size-3" />
                  </a>
                  <button
                    type="button"
                    title={t("删除", "Delete")}
                    onClick={() => void handleDelete(entry.path)}
                    className="rounded p-1 text-muted-foreground hover:text-destructive"
                  >
                    <Trash2 className="size-3" />
                  </button>
                </div>
              </div>
            ))
          )}
          <ListPager
            page={pagedEntries.page}
            pages={pagedEntries.pages}
            total={pagedEntries.total}
            onPage={pagedEntries.setPage}
          />
        </div>

        <div
          className={cn("min-w-0 rounded-lg border p-3", mode === "conversation" ? moduleToneClass("teal") : "bg-card")}
        >
          {!fileData ? (
            <p className="py-16 text-center text-muted-foreground">
              {t("从左侧选择文件进行预览或编辑", "Select a file on the left to preview or edit")}
            </p>
          ) : (
            <div key={fileData.path} className="space-y-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-2">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="break-all font-mono font-semibold">{fileData.path}</span>
                  <Badge variant="outline">{formatBytes(fileData.size)}</Badge>
                  <Badge variant="secondary">{fileData.mime}</Badge>
                  {fileData.truncated && <Badge variant="destructive">{t("已截断(1MB)", "Truncated (1MB)")}</Badge>}
                  {dirty && <Badge variant="destructive">{t("未保存", "Unsaved")}</Badge>}
                  {statusMsg && <Badge>{statusMsg}</Badge>}
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  {parsedTable && (
                    <Button size="sm" variant="outline" onClick={() => setTableMode((v) => !v)}>
                      {tableMode ? t("源码视图", "Source View") : t("表格视图", "Table View")}
                    </Button>
                  )}
                  {!fileData.is_binary && (
                    <Button size="sm" disabled={busy || !dirty || fileData.truncated} onClick={() => void handleSave()}>
                      <Save className="mr-1 size-3.5" />
                      {t("保存", "Save")}
                    </Button>
                  )}
                  <a
                    href={workspaceFileDownloadUrl(mode, targetId, fileData.path)}
                    className="inline-flex h-8 items-center gap-1 rounded-md border px-2.5 text-xs hover:bg-muted"
                  >
                    <Download className="size-3.5" />
                    {t("下载", "Download")}
                  </a>
                </div>
              </div>

              {mode !== "conversation" && project ? (
                <PublishArtifact
                  project={project}
                  task={mode === "exploration" ? targetId : undefined}
                  path={fileData.path}
                  disabled={busy || dirty}
                />
              ) : null}
              {fileData.is_binary ? (
                mode === "project" && /\.(docx|xlsx)$/i.test(fileData.path) ? (
                  <p className="py-8 text-center text-muted-foreground">
                    {t(
                      "发布后可预览提取的正文。查看原始排版请下载文件。",
                      "Preview extracted text after publication. Download for the original layout.",
                    )}
                  </p>
                ) : mode === "exploration" && /\.(docx|xlsx)$/i.test(fileData.path) ? (
                  <p className="py-8 text-center text-muted-foreground">
                    {t(
                      "如已提取正文，请在同一目录打开对应的 .txt 文件。",
                      "Open the adjacent .txt file if text was extracted.",
                    )}
                  </p>
                ) : binaryUrl && binaryMime.startsWith("image/") ? (
                  <img src={binaryUrl} alt={fileData.path} className="max-h-80 rounded border object-contain" />
                ) : binaryUrl && binaryMime === "application/pdf" ? (
                  <iframe src={binaryUrl} title={fileData.path} className="h-96 w-full rounded border" />
                ) : binaryUrl && binaryMime.startsWith("audio/") ? (
                  <audio controls src={binaryUrl} className="w-full">
                    <track kind="captions" />
                  </audio>
                ) : binaryUrl && binaryMime.startsWith("video/") ? (
                  <video controls src={binaryUrl} className="max-h-80 w-full rounded border">
                    <track kind="captions" />
                  </video>
                ) : (
                  <p className="py-12 text-center text-muted-foreground">
                    {t("二进制文件不支持文本预览，请直接下载查看。", "Binary file preview unavailable; use Download.")}
                  </p>
                )
              ) : tableMode && parsedTable ? (
                <div className="max-h-96 overflow-auto rounded border">
                  <table className="w-full border-collapse text-left font-mono text-[11px]">
                    <tbody>
                      {parsedTable.map((row, ri) => (
                        <tr key={ri} className={ri === 0 ? "bg-muted font-semibold" : "border-t"}>
                          {row.map((cell, ci) => (
                            <td key={ci} className="border-r px-2 py-1">
                              {cell}
                            </td>
                          ))}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              ) : (
                textView
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
