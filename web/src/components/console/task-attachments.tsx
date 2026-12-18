"use client";

import { useRef, useState } from "react";

import { Paperclip, Upload, X } from "lucide-react";

import { Button } from "@/components/ui/button";
import { type Locale, useLocale } from "@/lib/locale";
import { type Activity, RuntimeAPIError } from "@/lib/runtime-api";
import { appendTaskFiles, type TaskFile } from "@/lib/task-files";

import { materialError, needsOcrNotice, OcrNotice } from "./material-upload";

const mib = 1024 * 1024;

export function taskUploadError(err: unknown, locale: Locale) {
  if (!(err instanceof RuntimeAPIError)) return String(err);
  return taskFileMessage(err.code, locale);
}

function taskFileMessage(code: string | undefined, locale: Locale) {
  const zh = locale === "zh";
  switch (code) {
    case "attachment_batch_limit":
      return zh ? "每批最多 16 份，合计不超过 64 MiB。" : "Up to 16 files and 64 MiB per batch.";
    case "task_closed":
      return zh ? "任务已结束，无法追加附件。" : "This task has ended and no longer accepts files.";
    case "file_exists":
      return zh
        ? "原件或提取的文本与现有文件重名。整批未保存，请改名后重试。"
        : "A file or extracted text already exists. Nothing was saved. Rename and retry.";
    case "invalid_attachment_form":
      return zh ? "附件请求无效，请重新选择文件。" : "Invalid attachments. Select the files again.";
    default:
      return materialError((cn, en) => (zh ? cn : en), code);
  }
}

export function useTaskAttachments() {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const [files, setFiles] = useState<File[]>([]);
  const [error, setError] = useState("");
  function change(next: File[]) {
    const large = next.find((f) => f.size > 32 * mib);
    if (large) return setError(large.name + " · " + t("超过 32 MiB", "Exceeds 32 MiB"));
    if (next.length > 16 || next.reduce((sum, f) => sum + f.size, 0) > 64 * mib)
      return setError(t("每批最多 16 份，合计不超过 64 MiB。", "Up to 16 files and 64 MiB per batch."));
    if (new Set(next.map((f) => f.name)).size !== next.length)
      return setError(
        t("本次选择包含重名文件，请改名后重新选择。", "Duplicate names. Rename the files and select again."),
      );
    setError("");
    setFiles(next);
  }
  return { files, error, change };
}

type PickerProps = ReturnType<typeof useTaskAttachments> & {
  busy: boolean;
  append?: boolean;
};

export function TaskFilePicker({ files, error, change, busy, append }: PickerProps) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const input = useRef<HTMLInputElement>(null);
  const [drag, setDrag] = useState(false);
  function add(list: File[]) {
    if (!busy && list.length) change([...files, ...list]);
  }
  return (
    <section
      aria-label={t("任务附件", "Task attachments")}
      className={`min-w-0 space-y-2 rounded-lg border border-dashed p-3 text-xs ${drag ? "border-primary bg-accent" : "bg-card"}`}
      onDragOver={(e) => {
        e.preventDefault();
        setDrag(true);
      }}
      onDragLeave={(e) => {
        if (!(e.relatedTarget instanceof Node) || !e.currentTarget.contains(e.relatedTarget)) setDrag(false);
      }}
      onDrop={(e) => {
        e.preventDefault();
        setDrag(false);
        add(Array.from(e.dataTransfer.files));
      }}
    >
      <input
        ref={input}
        hidden
        type="file"
        multiple
        onChange={(e) => {
          add(Array.from(e.target.files ?? []));
          e.target.value = "";
        }}
      />
      <div className="flex flex-wrap items-center gap-2">
        <Button type="button" size="sm" variant="outline" disabled={busy} onClick={() => input.current?.click()}>
          <Paperclip />
          {append ? t("选择文件", "Choose files") : t("添加附件", "Add attachments")}
        </Button>
        <span className="text-muted-foreground">
          {t(
            "可拖入多个文件，单份 32 MiB，每批最多 16 份、64 MiB",
            "Drop files here. 32 MiB each, up to 16 files and 64 MiB total.",
          )}
        </span>
      </div>
      <p className="text-muted-foreground">
        {append
          ? t("文件保存在当前目录，仅本任务可用。", "Files stay in this task’s current folder.")
          : t("附件仅供本任务使用，保存后才会启动 Agent。", "Files are saved to this task before agents start.")}
      </p>
      {files.length > 0 && (
        <ul className="max-h-36 space-y-1 overflow-y-auto">
          {files.map((f) => (
            <li key={f.name} className="flex min-w-0 items-center gap-2">
              <span className="flex-1 truncate" title={f.name}>
                {f.name}
              </span>
              <span className="shrink-0 text-muted-foreground">{Math.ceil(f.size / 1024)} KiB</span>
              <Button
                type="button"
                disabled={busy}
                size="icon-xs"
                variant="ghost"
                aria-label={t("移除 ", "Remove ") + f.name}
                onClick={() => {
                  change(files.filter((file) => file !== f));
                }}
              >
                <X />
              </Button>
            </li>
          ))}
        </ul>
      )}
      {files.some(needsOcrNotice) && <OcrNotice />}
      {files.some((f) => f.type.startsWith("image/")) && (
        <p>{t("图片保留原件，不自动识别图中文字。", "Images are saved without OCR.")}</p>
      )}
      {error && (
        <div className="break-all text-destructive" role="alert">
          {error}
          <Button type="button" variant="ghost" size="sm" onClick={() => change(files)}>
            {t("忽略本次选择", "Discard this selection")}
          </Button>
        </div>
      )}
    </section>
  );
}

function FileReceipt({ files }: { files: TaskFile[] }) {
  const { locale } = useLocale();
  return (
    <ul className="space-y-1 text-xs">
      {files.map((f) => (
        <li key={f.path} className="break-all">
          <span className="font-mono">{f.path}</span>
          {f.text_path && (
            <span className="text-muted-foreground">
              {" "}
              · {locale === "zh" ? "提取正文" : "Extracted text"} {f.text_path}
            </span>
          )}
          {f.warning && (
            <span className="text-amber-700 dark:text-amber-400">
              {" "}
              · {locale === "zh" ? "已保存原件。" : "Original saved. "}
              {materialError((cn, en) => (locale === "zh" ? cn : en), f.warning)}
            </span>
          )}
        </li>
      ))}
    </ul>
  );
}

export function AttachmentActivity({ item }: { item: Activity }) {
  const { locale } = useLocale();
  let files: TaskFile[];
  try {
    files = JSON.parse(item.detail ?? "[]");
    if (!Array.isArray(files)) return <p>{item.summary}</p>;
  } catch {
    return <p>{item.summary}</p>;
  }
  return (
    <div className="rounded-lg border bg-card p-3 text-xs">
      <div className="mb-2 flex items-center gap-2 text-muted-foreground">
        <Paperclip className="size-3.5" />
        {locale === "zh" ? "已添加任务附件" : "Task attachments added"} ·{" "}
        {new Date(item.created_at).toLocaleTimeString()}
      </div>
      <FileReceipt files={files} />
    </div>
  );
}

export function TaskUpload({
  id,
  dir,
  paused,
  refresh,
}: {
  id: number;
  dir: string;
  paused: boolean;
  refresh: () => void;
}) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const { files, change, error: invalid } = useTaskAttachments();
  const [busy, wait] = useState(false);
  const [error, fail] = useState("");
  const [result, setResult] = useState<{ files: TaskFile[]; status: string }>();
  const label = paused
    ? t("上传，恢复后通知 Agent", "Upload and notify on resume")
    : t("上传并通知 Agent", "Upload and notify agents");
  async function upload() {
    if (!files.length || busy || invalid) return;
    wait(true);
    fail("");
    try {
      const saved = await appendTaskFiles(id, dir, files);
      setResult(saved);
      change([]);
      refresh();
    } catch (err) {
      fail(taskUploadError(err, locale));
    } finally {
      wait(false);
    }
  }
  return (
    <div className="space-y-2">
      <TaskFilePicker
        append
        error={invalid}
        files={files}
        busy={busy}
        change={(next) => {
          change(next);
          fail("");
          setResult(undefined);
        }}
      />
      {!!files.length && (
        <Button type="button" size="sm" onClick={upload} disabled={busy || !!invalid}>
          <Upload />
          {busy ? t("正在上传并解析…", "Uploading…") : label}
        </Button>
      )}
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
      {result && (
        <div role="status" className="space-y-1 rounded-lg bg-muted p-3">
          <p>
            {result.status === "paused"
              ? t("已上传，恢复任务后 Agent 可见。", "Saved. Agents will see these files on resume.")
              : t(
                  "已上传并通知 Agent，下一次模型请求可见。",
                  "Uploaded. Agents will see these files on their next model call.",
                )}
          </p>
          <FileReceipt files={result.files} />
        </div>
      )}
    </div>
  );
}
