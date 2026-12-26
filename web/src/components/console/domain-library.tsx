"use client";
import { useCallback, useEffect, useState } from "react";

import { ListPager, ModuleBlock, usePagedItems } from "@/components/console/detail-layout";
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
import { type DocumentSegment, isMarkdownFile, readDocumentPage } from "@/lib/file-preview";
import { useLocale } from "@/lib/locale";
import { type Exploration, RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

import { ArtifactImport, type ImportSource } from "./artifact-import";
import { MarkdownFileView } from "./markdown-file-view";
import { materialError } from "./material-upload";
import { artifactKindLabel } from "./task-dependencies";
import { CopyAddressButton } from "./wallet-panel";

function parseWalletSummary(summary: string): { alias?: string; evm?: string; sol?: string; note?: string } | null {
  if (!summary || !summary.startsWith("Wallet: ")) return null;
  const out: { alias?: string; evm?: string; sol?: string; note?: string } = {};
  for (const seg of summary.split(" | ")) {
    if (seg.startsWith("Wallet: ")) out.alias = seg.slice(8).trim();
    else if (seg.startsWith("EVM: ")) out.evm = seg.slice(5).trim();
    else if (seg.startsWith("SOL: ")) out.sol = seg.slice(5).trim();
    else if (seg.startsWith("Note: ")) out.note = seg.slice(6).trim();
  }
  return out.alias ? out : null;
}

type Props = {
  onImported?: (message: string) => void;
  project: string;
  task?: number;
  current?: Exploration;
  fileChanges?: number;
  onChanged?: () => void;
};
type Item = ImportSource & {
  summary: string;
  research_version_id?: number;
  research_report?: boolean;
  text_size?: number;
  sha256: string;
  excerpt?: string;
  match_offset?: number;
  created_at: string;
  withdrawn_at?: string;
  referenced_at?: string;
};
const base = (project: string) => `/api/v1/projects/${project}/artifacts`;
function useText() {
  const { locale } = useLocale();
  return useCallback((zh: string, en: string) => (locale === "zh" ? zh : en), [locale]);
}

function DocumentPreview({ project, item }: { project: string; item: Item }) {
  const t = useText();
  const [offsets, setOffsets] = useState([item.match_offset ?? 0]);
  const [part, setPart] = useState<DocumentSegment>();
  const [failed, setFailed] = useState(false);
  const offset = offsets.at(-1) ?? 0;
  const url = `${base(project)}/${item.id}`;
  const markdown = isMarkdownFile(item.source_path);
  useEffect(() => {
    const controller = new AbortController();
    readDocumentPage(offset, markdown, (start) =>
      runtimeFetch<DocumentSegment>(`${url}?preview=${start}`, { signal: controller.signal, cache: "no-store" }),
    )
      .then((data) => {
        if (!controller.signal.aborted) setPart(data);
      })
      .catch(() => {
        if (!controller.signal.aborted) setFailed(true);
      });
    return () => controller.abort();
  }, [url, offset, markdown]);
  function jump(next: number[]) {
    setPart(undefined);
    setOffsets(next);
  }
  if (failed) return <p role="alert">{t("读取正文失败，请重新打开预览。", "Reopen the preview to retry.")}</p>;
  if (!part) return <p role="status">{t("正在读取正文…", "Loading text…")}</p>;
  if (part.binary) return <p>{t("请下载二进制文件查看", "Download to view binary data")}</p>;
  const source = (
    <pre className="max-h-60 overflow-auto whitespace-pre-wrap break-all rounded bg-muted p-3 text-xs">{part.text}</pre>
  );
  return (
    <div className="space-y-2">
      {markdown ? (
        <MarkdownFileView path={item.source_path} text={part.text} partial={offset > 0 || !part.eof}>
          {source}
        </MarkdownFileView>
      ) : (
        source
      )}
      <div className="flex flex-wrap gap-2">
        {!!offsets[0] && (
          <Button size="sm" variant="outline" onClick={() => jump([0])}>
            {t("从头阅读", "Start")}
          </Button>
        )}
        {offsets.length > 1 && (
          <Button size="sm" variant="outline" onClick={() => jump(offsets.slice(0, -1))}>
            {t("上一段", "Previous chunk")}
          </Button>
        )}
        {!part.eof && (
          <Button size="sm" variant="outline" onClick={() => jump([...offsets, part.next_offset])}>
            {t("下一段", "Next chunk")}
          </Button>
        )}
      </div>
    </div>
  );
}

export function PublishArtifact({ project, task, path, disabled }: Props & { path: string; disabled: boolean }) {
  const t = useText();
  const [open, toggle] = useState(false);
  const [busy, wait] = useState(false);
  const [note, notice] = useState("");
  const [dialogError, setDialogError] = useState("");
  const [name, setName] = useState(path.split("/").pop() ?? "");
  const [kind, setKind] = useState("");
  const [summary, describe] = useState("");
  const [preview, setPreview] = useState(false);
  const [active, setActive] = useState<Item | null>();
  const reference = `/api/v1/projects/${project}/files/reference?path=${encodeURIComponent(path)}`;
  useEffect(() => {
    if (task) return;
    const controller = new AbortController();
    runtimeFetch<{ version: Item | null }>(reference, { signal: controller.signal, cache: "no-store" })
      .then((r) => {
        if (!controller.signal.aborted) setActive(r.version);
      })
      .catch(() => {
        if (!controller.signal.aborted)
          notice(t("无法获取参考状态，请重新打开文件。", "Reopen the file to check sharing."));
      });
    return () => controller.abort();
  }, [reference, task, t]);

  async function disable() {
    if (
      !confirm(
        t(
          "撤回此路径在本领域发布的所有版本？已有引用记录和已读取的副本将保留。",
          "Withdraw all versions published from this path? Receipts and copies already read remain.",
        ),
      )
    )
      return;
    wait(true);
    try {
      await runtimeMutate(reference, undefined, "DELETE");
      setActive(null);
      notice(t("已停止参考", "Sharing disabled"));
      window.dispatchEvent(new Event("aegiss:published"));
    } catch {
      notice(t("撤回失败，请重试。", "Could not withdraw. Retry."));
    } finally {
      wait(false);
    }
  }
  async function publish(quick = false) {
    wait(true);
    if (quick) notice("");
    else setDialogError("");
    try {
      const saved = await runtimeMutate<Item>(base(project), {
        source_task: task,
        source_path: path,
        name: quick ? path.split("/").pop() : name,
        summary: quick ? "" : summary,
        require_text: quick,
        kind: quick ? "" : kind,
      });
      if (!task) setActive(saved);
      notice(`${t("已发布", "Published")} · ${saved.name} v${saved.version}`);
      toggle(false);
      window.dispatchEvent(new Event("aegiss:published"));
    } catch (err) {
      const msg = materialError(t, err instanceof RuntimeAPIError ? err.code : undefined);
      if (quick) notice(msg);
      else setDialogError(msg);
    } finally {
      wait(false);
    }
  }
  return (
    <div className="space-y-2 border-b p-3 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        {!task && (
          <label className="flex items-center gap-2">
            <input
              type="checkbox"
              checked={!!active}
              disabled={busy || active === undefined || (!active && !!disabled)}
              onChange={(e) => void (e.target.checked ? publish(true) : disable())}
            />
            {t("允许 Agent 参考", "Share with agents")}
          </label>
        )}
        <Button
          disabled={busy || disabled || (!task && active === undefined)}
          size="sm"
          variant="outline"
          onClick={() => {
            setDialogError("");
            setKind(path.toLowerCase().endsWith(".bgwkey") ? "wallet" : "");
            setName(path.split("/").pop() ?? "");
            toggle(true);
          }}
        >
          {t("发布到成果库", "Publish to library")}
        </Button>
        {active?.text_size !== undefined && (
          <Button size="sm" variant="outline" onClick={() => setPreview(!preview)}>
            {preview ? t("收起正文", "Hide text") : t("预览已发布正文", "Preview published text")}
          </Button>
        )}
        <span role="status">{note}</span>
      </div>
      {!task && (
        <p className="text-muted-foreground">
          {active
            ? `#${active.id} · v${active.version} · ` +
              t(
                "修改原稿后需重新发布。关闭将撤回此路径的所有版本。",
                "Republish after edits. Turning off withdraws all versions at this path.",
              )
            : t(
                "开启后将当前文件发布到本领域成果库，任务和对话均可检索。",
                "Enable to publish this file for tasks and chats in the current domain.",
              )}
        </p>
      )}
      {preview && active && <DocumentPreview key={active.id} project={project} item={active} />}
      <Dialog
        open={open}
        onOpenChange={(v) => {
          if (!busy) {
            toggle(v);
            if (!v) setDialogError("");
          }
        }}
      >
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t("发布到成果库", "Publish to library")}</DialogTitle>
            <DialogDescription>
              {t(
                "本领域任务和对话可读取此快照。同名发布会新增版本。上限 32 MiB，请先移除敏感信息。",
                "Tasks and chats in this domain can read the snapshot. Publishing the same name adds a version. Remove sensitive data first. Limit 32 MiB.",
              )}
            </DialogDescription>
          </DialogHeader>
          <form
            className="space-y-3 text-xs"
            onSubmit={(e) => {
              e.preventDefault();
              void publish();
            }}
          >
            <label htmlFor={`artifact-name-${project}`} className="grid gap-1.5">
              <span>{t("成果名称", "Artifact name")}</span>
              <Input
                id={`artifact-name-${project}`}
                aria-label={t("成果名称", "Artifact name")}
                value={name}
                onChange={(e) => setName(e.target.value)}
                required
                autoFocus
              />
            </label>
            <label className="grid gap-1.5">
              <span>{t("成果类型", "Artifact type")}</span>
              <select
                name="artifactKind"
                className="h-9 rounded-md border bg-background px-2"
                value={kind}
                onChange={(e) => setKind(e.target.value as "file" | "material" | "wallet")}
              >
                <option value="">{t("自动识别（按文件名）", "Automatic (by filename)")}</option>
                <option value="material">{t("资料 · 供其他任务引用", "Material · reference from other tasks")}</option>
                <option value="file">{t("文件 / 程序 · 导入工作区", "File / program · import to workspace")}</option>
                <option value="wallet">
                  {t("钱包 · .bgwkey（仅暴露公开地址）", "Wallet · .bgwkey (public addresses only)")}
                </option>
              </select>
            </label>
            <label htmlFor={`artifact-summary-${project}`} className="grid gap-1.5">
              <span>{t("摘要与适用范围", "Summary and applicability")}</span>
              <Input
                id={`artifact-summary-${project}`}
                placeholder={t("摘要与适用范围", "Summary and applicability")}
                value={summary}
                onChange={(e) => describe(e.target.value)}
              />
            </label>
            {dialogError && (
              <p role="alert" className="rounded-md bg-destructive/10 px-3 py-2 text-destructive">
                {dialogError}
              </p>
            )}
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={busy}
                onClick={() => {
                  toggle(false);
                  setDialogError("");
                }}
              >
                {t("取消", "Cancel")}
              </Button>
              <Button type="submit" size="sm" disabled={busy || disabled || !name.trim()}>
                {t("确认发布", "Publish version")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
}

export function ArtifactLibrary(props: Props) {
  return <ArtifactList key={props.project} {...props} />;
}

export function WorkspaceArtifactPicker({
  project,
  current,
  onImported,
}: {
  project: string;
  current: Exploration;
  onImported: (message: string) => void;
}) {
  const t = useText();
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button type="button" variant="outline" size="sm" onClick={() => setOpen(true)}>
        {t("从成果库导入", "Import from library")}
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="max-h-[88dvh] overflow-y-auto sm:max-w-xl">
          <DialogHeader>
            <DialogTitle>
              {t("选择文件或程序", "Select files or programs")} · #{current.id}
            </DialogTitle>
            <DialogDescription>
              {t(
                "选择同领域的文件或程序，复制到当前任务的工作区根目录。",
                "Copy files or programs from this domain into the task workspace root.",
              )}
            </DialogDescription>
          </DialogHeader>
          <ArtifactList
            picker
            project={project}
            task={current.id}
            current={current}
            onImported={(msg) => {
              setOpen(false);
              onImported(msg);
            }}
          />
        </DialogContent>
      </Dialog>
    </>
  );
}

function isEditableTextArtifact(path: string, textSize?: number) {
  if (textSize == null) return false;
  return /\.(txt|md|markdown|csv|tsv|json|jsonl|yaml|yml|xml|html|htm|py|sh|js|ts|tsx|jsx|go|sql|ini|toml|log)$/i.test(
    path,
  );
}

function EditArtifactDialog({
  project,
  item,
  onClose,
  onSaved,
}: {
  project: string;
  item: Item;
  onClose: () => void;
  onSaved: (message: string) => void;
}) {
  const t = useText();
  const zh = useLocale().locale === "zh";
  const [name, setName] = useState(item.name);
  const [summary, setSummary] = useState(item.summary);
  const [kind, setKind] = useState(item.kind);
  const editableText = isEditableTextArtifact(item.source_path, item.text_size);
  const [content, setContent] = useState("");
  const [originalContent, setOriginalContent] = useState("");
  const [loadingText, setLoadingText] = useState(editableText);
  const [busy, setBusy] = useState(false);
  const [errMsg, setErrMsg] = useState("");

  useEffect(() => {
    if (!editableText) return;
    const controller = new AbortController();
    setLoadingText(true);
    runtimeFetch<DocumentSegment>(`${base(project)}/${item.id}?preview=0`, {
      signal: controller.signal,
      cache: "no-store",
    })
      .then((res) => {
        if (controller.signal.aborted) return;
        if (!res.binary && res.eof) {
          setContent(res.text);
          setOriginalContent(res.text);
        } else {
          setErrMsg(t("文件过大或为二进制格式，仅支持修改元数据。", "File is large or binary; metadata editing only."));
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setErrMsg(t("加载正文失败，仅支持修改元数据。", "Failed to load content; metadata editing only."));
        }
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoadingText(false);
      });
    return () => controller.abort();
  }, [project, item.id, editableText, t]);

  async function save() {
    if (!name.trim()) {
      setErrMsg(t("名称不能为空", "Name is required"));
      return;
    }
    setBusy(true);
    setErrMsg("");
    try {
      const payload: Record<string, string> = {
        name: name.trim(),
        summary,
        kind,
      };
      if (editableText && !loadingText && content !== originalContent) {
        payload.content = content;
      }
      await runtimeMutate(`${base(project)}/${item.id}`, payload, "PATCH");
      onSaved(
        payload.content !== undefined
          ? t(`已保存新版本：${name.trim()}`, `Saved new version: ${name.trim()}`)
          : t(`已更新：${name.trim()}`, `Updated: ${name.trim()}`),
      );
    } catch (e) {
      setErrMsg(e instanceof RuntimeAPIError && e.code ? e.code : t("保存失败，请重试", "Save failed. Please retry."));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog open onOpenChange={(next) => !next && !busy && onClose()}>
      <DialogContent
        className="sm:max-w-2xl"
        onInteractOutside={(e) => e.preventDefault()}
        onEscapeKeyDown={(e) => {
          if (busy) e.preventDefault();
        }}
      >
        <DialogHeader className="min-w-0 pr-8">
          <DialogTitle>{t("编辑成果库文件", "Edit library item")}</DialogTitle>
          <DialogDescription className="break-all">
            {item.source_path} · v{item.version} · #{item.id}
          </DialogDescription>
        </DialogHeader>
        <div className="min-w-0 space-y-3">
          <div className="space-y-1">
            <label htmlFor={`edit-art-name-${item.id}`} className="font-medium text-xs">
              {t("名称", "Name")}
            </label>
            <Input
              id={`edit-art-name-${item.id}`}
              value={name}
              disabled={busy}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <label htmlFor={`edit-art-kind-${item.id}`} className="font-medium text-xs">
              {t("类型", "Type")}
            </label>
            <select
              id={`edit-art-kind-${item.id}`}
              className="h-9 w-full rounded-md border bg-background px-2 text-sm"
              value={kind}
              disabled={busy}
              onChange={(e) => setKind(e.target.value as "file" | "material" | "wallet")}
            >
              <option value="material">{artifactKindLabel("material", zh)}</option>
              <option value="file">{artifactKindLabel("file", zh)}</option>
              <option value="wallet">{artifactKindLabel("wallet", zh)}</option>
            </select>
          </div>
          <div className="space-y-1">
            <label htmlFor={`edit-art-summary-${item.id}`} className="font-medium text-xs">
              {t("摘要", "Summary")}
            </label>
            <Input
              id={`edit-art-summary-${item.id}`}
              value={summary}
              disabled={busy}
              onChange={(e) => setSummary(e.target.value)}
            />
          </div>
          {editableText && (
            <div className="space-y-1">
              <label htmlFor={`edit-art-content-${item.id}`} className="font-medium text-xs">
                {t("正文内容（修改后会生成新版本）", "Content (creates a new version on change)")}
              </label>
              <Textarea
                id={`edit-art-content-${item.id}`}
                rows={10}
                className="font-mono text-xs"
                value={content}
                disabled={busy || loadingText}
                placeholder={loadingText ? t("正在读取正文…", "Loading content…") : undefined}
                onChange={(e) => setContent(e.target.value)}
              />
            </div>
          )}
          {errMsg && (
            <p role="alert" className="text-destructive text-xs">
              {errMsg}
            </p>
          )}
        </div>
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={onClose}>
            {t("取消", "Cancel")}
          </Button>
          <Button disabled={busy || loadingText} onClick={() => void save()}>
            {busy ? t("正在保存…", "Saving…") : t("保存", "Save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function ArtifactList({
  project,
  task,
  current,
  onChanged,
  fileChanges,
  onImported,
  picker = false,
}: Props & { picker?: boolean }) {
  const zh = useLocale().locale === "zh";
  const [kind, setKind] = useState(picker ? "file" : "");
  const [selected, select] = useState<Item[]>([]);
  const [dialog, openDialog] = useState<{ task: Exploration; sources: Item[] }>();
  const [receipt, report] = useState("");
  const canImport = picker && current && current.id === task && !!current.revision;
  function start(sources: Item[]) {
    if (canImport && sources.every((a) => a.kind === "file")) openDialog({ task: current, sources });
  }

  const t = useText();
  const [query, search] = useState("");
  const [items, set] = useState<Item[]>([]);
  const [error, fail] = useState(false);
  const [loading, setLoading] = useState(true);
  const [busy, wait] = useState(false);
  const [pages, page] = useState<number[]>([]);
  const [preview, show] = useState<number>();
  const [editing, setEditing] = useState<Item>();
  const paged = usePagedItems(items, `${query}|${kind}|${pages.join("-")}|${items.map((item) => item.id).join(",")}`);
  const root = base(project);
  useEffect(() => {
    function reload() {
      page([]);
      search("");
    }
    window.addEventListener("aegiss:published", reload);
    return () => window.removeEventListener("aegiss:published", reload);
  }, []);
  // Recheck recorded workspace paths when a local file was created or removed.
  // biome-ignore lint/correctness/useExhaustiveDependencies: refresh on workspace edits and task revisions
  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    const params = new URLSearchParams({ task: String(task ?? 0), kind, q: query, before: String(pages.at(-1) ?? 0) });
    if (picker) params.set("active_only", "true");
    const timer = setTimeout(() => {
      runtimeFetch<{ items: Item[] }>(`${root}?${params}`, { signal: controller.signal, cache: "no-store" })
        .then((r) => {
          if (!controller.signal.aborted) {
            set(r.items);
            select((old) =>
              old.map((item) => r.items.find((a) => a.id === item.id) ?? item).filter((item) => !item.withdrawn_at),
            );
            fail(false);
          }
        })
        .catch(() => {
          if (!controller.signal.aborted) fail(true);
        })
        .finally(() => {
          if (!controller.signal.aborted) setLoading(false);
        });
    }, 150);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [root, task, query, pages, fileChanges, current?.revision, kind, picker]);
  async function removeArtifact(item: Item) {
    if (
      !confirm(
        t(
          `确定从领域成果库删除「${item.name}」v${item.version}？删除后所有任务将立即不再可见该版本（历史回执保留）。`,
          `Delete "${item.name}" v${item.version} from the domain library? It will immediately disappear from all tasks.`,
        ),
      )
    )
      return;
    wait(true);
    fail(false);
    try {
      report("");
      await runtimeMutate(`${root}/${item.id}`, undefined, "DELETE");
      report(`${item.name} · ${t("已删除", "Deleted")}`);
      page((old) => [...old]);
    } catch {
      fail(true);
    } finally {
      wait(false);
    }
  }
  return (
    <div className={task ? "space-y-3" : "space-y-4 text-sm"}>
      <ModuleBlock title={picker ? undefined : t("筛选与搜索", "Filter and search")}>
        <div className="flex flex-wrap items-center gap-2">
          {!picker && (
            <select
              name="filterArtifactKind"
              aria-label={t("筛选成果类型", "Filter by artifact type")}
              className="h-9 rounded-md border bg-background px-2 text-sm"
              value={kind}
              onChange={(e) => {
                setKind(e.target.value);
                show(undefined);
                page([]);
              }}
            >
              <option value="">{t("全部类型", "All types")}</option>
              <option value="material">{artifactKindLabel("material", zh)}</option>
              <option value="file">{artifactKindLabel("file", zh)}</option>
              <option value="wallet">{artifactKindLabel("wallet", zh)}</option>
            </select>
          )}
          <Input
            aria-label={t("搜索名称、摘要或正文", "Search name, summary or text")}
            className="min-w-40 flex-1"
            placeholder={t("搜索名称、摘要或正文", "Search name, summary or text")}
            value={query}
            onChange={(e) => {
              show(undefined);
              search(e.target.value);
              page([]);
            }}
          />
        </div>
      </ModuleBlock>
      {picker && canImport && (
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" disabled={!selected.length || busy} onClick={() => start(selected)}>
            {t("下一步", "Next")}
          </Button>
          <span className="text-muted-foreground text-xs">
            {t("已选", "Selected")} {selected.length} / 16
          </span>
          {!!selected.length && (
            <Button variant="ghost" size="sm" onClick={() => select([])}>
              {t("清空选择", "Clear selection")}
            </Button>
          )}
        </div>
      )}
      {editing && (
        <EditArtifactDialog
          project={project}
          item={editing}
          onClose={() => setEditing(undefined)}
          onSaved={(message) => {
            setEditing(undefined);
            report(message);
            page((old) => [...old]);
            onChanged?.();
          }}
        />
      )}
      {dialog && (
        <ArtifactImport
          {...dialog}
          copyOnlyByDefault={picker}
          close={() => openDialog(undefined)}
          saved={(message) => {
            report(message);
            openDialog(undefined);
            select([]);
            page((old) => [...old]);
            if (dialog.sources.some((a) => a.kind === "file")) onImported?.(message);
            onChanged?.();
          }}
        />
      )}
      {receipt && (
        <p role="status" className="text-sm [overflow-wrap:anywhere]">
          {receipt}
        </p>
      )}
      {error && <p role="alert">{t("操作失败，请刷新后重试", "Could not complete the action. Refresh and retry.")}</p>}
      {loading && <p role="status">{t("正在加载…", "Loading…")}</p>}
      {!loading && !items.length && !error && (
        <p className="text-muted-foreground">
          {picker
            ? t(
                "暂无匹配的文件或程序，请检查搜索条件或发布类型。",
                "No matching files or programs. Check the search or publication type.",
              )
            : t("暂无匹配的成果", "No matching versions")}
        </p>
      )}
      {paged.items.map((a) => {
        const material = a.kind === "material";
        const checked = selected.some((v) => v.id === a.id);
        const selector = picker && canImport && !material && !a.withdrawn_at && (
          <input
            type="checkbox"
            id={`workspace-artifact-${a.id}`}
            name="pickWorkspaceArtifact"
            aria-label={`${t("选择", "Select")} ${a.name} v${a.version} #${a.id}`}
            checked={checked}
            disabled={busy || (!checked && selected.length >= 16)}
            onChange={() => select((old) => (checked ? old.filter((v) => v.id !== a.id) : [...old, a]))}
          />
        );
        if (picker)
          return (
            <label
              htmlFor={`workspace-artifact-${a.id}`}
              key={a.id}
              className="flex cursor-pointer items-center gap-3 rounded-lg border border-background/70 bg-background/75 px-3 py-2 dark:border-white/10 dark:bg-background/40"
            >
              {selector}
              <span className="wrap-anywhere min-w-0 text-sm">
                <strong>{a.name}</strong> · v{a.version} · #{a.id}
                <span className="block text-muted-foreground text-xs">
                  {a.source_task ? `${t("任务", "Task")} #${a.source_task} · ` : ""}
                  {a.source_path} · {Math.ceil(a.size / 1024)} KiB
                </span>
                {a.imported_path && (
                  <span className="text-xs">
                    {a.import_missing ? t("副本缺失", "Copy missing") : t("已导入", "Imported")} · {a.imported_path}
                  </span>
                )}
              </span>
            </label>
          );
        return (
          <article
            key={a.id}
            className="min-w-0 space-y-2 rounded-lg border border-background/70 bg-background/75 p-3 [overflow-wrap:anywhere] dark:border-white/10 dark:bg-background/40"
          >
            <div className="flex flex-wrap items-center gap-2">
              <strong>{a.name}</strong>
              <Badge variant="secondary">{artifactKindLabel(a.kind, zh)}</Badge>
              <Badge variant="outline">
                v{a.version} · #{a.id}
              </Badge>
              {a.withdrawn_at && <Badge variant="secondary">{t("已撤回", "Withdrawn")}</Badge>}
            </div>
            {a.excerpt && <blockquote className="whitespace-pre-wrap border-l-2 pl-2 text-sm">{a.excerpt}</blockquote>}
            {a.kind === "wallet"
              ? (() => {
                  const wm = parseWalletSummary(a.summary);
                  return wm ? (
                    <div className="flex flex-wrap items-center gap-2 text-xs">
                      {wm.evm && <CopyAddressButton value={wm.evm} label="EVM" />}
                      {wm.sol && <CopyAddressButton value={wm.sol} label="SOL" />}
                      {wm.note && <span className="text-muted-foreground">{wm.note}</span>}
                    </div>
                  ) : (
                    a.summary && <p>{a.summary}</p>
                  );
                })()
              : a.summary && <p>{a.summary}</p>}
            <div className="text-muted-foreground text-xs">
              {a.source_task ? (
                <a className="underline" href={`/tasks/?project=${project}&id=${a.source_task}&tab=files`}>
                  {t("任务", "Task")} #{a.source_task}
                </a>
              ) : (
                t("领域资料", "Domain materials")
              )}{" "}
              · {a.source_path} · {a.size} B · {new Date(a.created_at).toLocaleString()}
              <p className="font-mono">SHA-256 {a.sha256}</p>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                disabled={busy}
                onClick={() => show(preview === a.id ? undefined : a.id)}
              >
                {t("预览", "Preview")}
              </Button>
              <a className="underline" href={`${root}/${a.id}`}>
                {t("下载", "Download")}
              </a>
              {!a.withdrawn_at && (
                <>
                  <Button variant="outline" size="sm" disabled={busy} onClick={() => setEditing(a)}>
                    {t("编辑", "Edit")}
                  </Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    className="text-destructive hover:text-destructive"
                    disabled={busy}
                    onClick={() => removeArtifact(a)}
                  >
                    {t("删除", "Delete")}
                  </Button>
                </>
              )}
            </div>
            {preview === a.id && <DocumentPreview project={project} item={a} />}
          </article>
        );
      })}
      <ListPager
        page={paged.page}
        pages={paged.pages}
        total={paged.total}
        hasPrev={paged.page > 0 || pages.length > 0}
        hasNext={paged.page + 1 < paged.pages || items.length === 50}
        onPrev={() => {
          if (paged.page > 0) paged.setPage(paged.page - 1);
          else page(pages.slice(0, -1));
        }}
        onNext={() => {
          if (paged.page + 1 < paged.pages) paged.setPage(paged.page + 1);
          else if (items.length === 50) page([...pages, items[49].id]);
        }}
      />
    </div>
  );
}
