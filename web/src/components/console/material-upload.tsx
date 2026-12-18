"use client";

import { useEffect, useRef, useState } from "react";

import Link from "next/link";

import { Upload, X } from "lucide-react";

import { Button } from "@/components/ui/button";
import { useLocale } from "@/lib/locale";
import { RuntimeAPIError, runtimeFetch } from "@/lib/runtime-api";

type Translate = (zh: string, en: string) => string;
export function materialError(t: Translate, code?: string) {
  switch (code) {
    case "file_exists":
      return t("已存在同名文件，请改名后上传", "Already exists. Rename and retry.");
    case "invalid_file_path":
    case "cannot_create_file":
      return t("请检查文件名和目标目录", "Check the file name and destination folder.");
    case "upload_too_large":
      return t("超过 32 MiB", "Exceeds 32 MiB");
    case "material_limit":
      return t("文档超过解析限制，请拆分后重试", "Extraction limit reached. Split the document.");
    case "no_readable_text":
      return t(
        "未找到可读正文。请先用外部工具做 OCR 或转成文本。",
        "No readable text. Run OCR externally or convert to text.",
      );
    case "invalid_document":
      return t("无法解析，请检查格式或移除文档密码", "Check the format or remove password protection.");
    default:
      return t("操作失败，请刷新后重试", "Operation failed. Refresh and retry.");
  }
}

type Outcome = { name: string; message: string; warning?: boolean };
type Saved = { version?: { version: number }; reference_error?: string };

export function needsOcrNotice(file: File) {
  return (
    /\.(pdf|docx?)$/i.test(file.name) ||
    [
      "application/pdf",
      "application/msword",
      "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    ].includes(file.type)
  );
}

export function OcrNotice() {
  const { locale } = useLocale();
  const t: Translate = (zh, en) => (locale === "zh" ? zh : en);
  return (
    <p
      role="status"
      className="rounded-md bg-amber-50 px-3 py-2 text-amber-950 dark:bg-amber-950/40 dark:text-amber-200"
    >
      {t(
        "当前不支持 OCR。PDF 和 Word（DOCX）只提取已有文本，无法识别扫描页或插图里的文字。需要这些内容时，请先做 OCR，再上传带文字层的文档。",
        "OCR is unavailable. Only existing text is extracted from PDF and Word (DOCX) files. To include text in scans or embedded images, run OCR first and upload a searchable document.",
      )}
    </p>
  );
}

export function MaterialUpload({ project, dir, refresh }: { project: string; dir: string; refresh: () => void }) {
  const { locale } = useLocale();
  const t: Translate = (zh, en) => (locale === "zh" ? zh : en);
  const input = useRef<HTMLInputElement>(null);
  const [share, setShare] = useState(false);
  const [drag, setDrag] = useState(false);
  const [progress, setProgress] = useState("");
  const [hasDocuments, setHasDocuments] = useState(false);
  const [results, setResults] = useState<Outcome[]>([]);
  const latestRefresh = useRef(refresh);
  useEffect(() => {
    latestRefresh.current = refresh;
  }, [refresh]);
  const active = useRef<AbortController | null>(null);
  useEffect(() => () => active.current?.abort(), []);

  async function upload(files: File[]) {
    if (active.current || !files.length) return;
    const controller = new AbortController();
    active.current = controller;
    setResults([]);
    setHasDocuments(files.some(needsOcrNotice));
    // Submit one file per request. A conflict never interrupts the rest of the batch.
    for (const [index, file] of files.entries()) {
      if (controller.signal.aborted) return;
      setProgress(`${index + 1} / ${files.length} · ${file.name}`);
      const path = dir ? `${dir}/${file.name}` : file.name;
      const params = new URLSearchParams({ path, reference: String(share) });
      let outcome: Outcome;
      try {
        if (file.size > 32 * 1024 * 1024) throw new RuntimeAPIError("", 413, "upload_too_large");
        const saved = await runtimeFetch<Saved>(`/api/v1/projects/${project}/files/upload?${params}`, {
          method: "POST",
          headers: { "Content-Type": "application/octet-stream" },
          body: file,
          signal: controller.signal,
        });
        outcome = {
          name: file.name,
          warning: !!saved.reference_error,
          message: saved.version
            ? t("Agent 可参考", "Shared with agents") + " · v" + saved.version.version
            : saved.reference_error
              ? t("已保存原稿，未发布。", "Draft saved, not published. ") + materialError(t, saved.reference_error)
              : t("仅保存原稿", "Draft saved"),
        };
      } catch (err) {
        if (controller.signal.aborted) return;
        outcome = {
          name: file.name,
          warning: true,
          message: materialError(t, err instanceof RuntimeAPIError ? err.code : undefined),
        };
      }
      setResults((prev) => [...prev, outcome]);
    }
    active.current = null;
    setProgress("");
    latestRefresh.current();
  }

  return (
    <section
      aria-label={t("上传领域资料", "Upload domain materials")}
      className={`space-y-2 rounded-lg border border-dashed p-3 ${drag ? "border-primary bg-accent" : "bg-card"}`}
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
        void upload(Array.from(e.dataTransfer.files));
      }}
    >
      <div className="flex flex-wrap items-center gap-3">
        <input
          hidden
          ref={input}
          type="file"
          multiple
          onChange={(e) => {
            void upload(Array.from(e.target.files ?? []));
            e.target.value = "";
          }}
        />
        <Button size="sm" disabled={!!progress} onClick={() => input.current?.click()}>
          <Upload />
          {t("上传文件", "Upload files")}
        </Button>
        <span className="text-muted-foreground">
          {t("可拖入多个文件，每份最多 32 MiB", "Drop multiple files, up to 32 MiB each")}
        </span>
        <label className="flex items-center gap-2 sm:ml-auto">
          <input type="checkbox" checked={share} disabled={!!progress} onChange={(e) => setShare(e.target.checked)} />
          {t("上传后允许 Agent 参考", "Share with agents after upload")}
        </label>
      </div>
      <p className="text-muted-foreground">
        {share
          ? t(
              "将发布到本领域成果库，任务和对话均可检索。请先移除敏感信息。",
              "Publishes to this domain’s library for tasks and chats. Remove sensitive data first.",
            )
          : t(
              "默认仅保存原稿。支持提取 UTF-8 文本、文字版 PDF、DOCX 和 XLSX 正文。",
              "Drafts stay private. Extract text from UTF-8 files, text PDFs, DOCX and XLSX.",
            )}{" "}
        <Link href={`/artifacts/?project=${project}`} className="underline underline-offset-2">
          {t("搜索已发布正文", "Search published text")}
        </Link>
      </p>
      {hasDocuments && (progress || results.length > 0) && <OcrNotice />}
      {progress && (
        <p role="status" className="break-all">
          {t("正在处理", "Processing")} {progress}
        </p>
      )}
      {results.length > 0 && (
        <div className="flex items-start gap-2 border-t pt-2">
          <ul aria-live="polite" className="max-h-36 min-w-0 flex-1 space-y-1 overflow-auto">
            {results.map((r, i) => (
              <li key={i} className="flex flex-wrap justify-between gap-1 break-all">
                <span>{r.name}</span>
                <span className={r.warning ? "text-destructive" : "text-muted-foreground"}>{r.message}</span>
              </li>
            ))}
          </ul>
          {!progress && (
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label={t("关闭上传结果", "Dismiss results")}
              onClick={() => setResults([])}
            >
              <X />
            </Button>
          )}
        </div>
      )}
    </section>
  );
}
