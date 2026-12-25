"use client";

import { useEffect, useMemo, useState } from "react";

import { CodeXml, Download, Eye, Loader2, Table2 } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { type DeduplicatedDelivery, formatDeliverySize } from "@/lib/delivery-list";
import { isMarkdownFile, tableRows, viewerType } from "@/lib/file-preview";
import { useLocale } from "@/lib/locale";

import Markdown from "./markdown";

const MAX_TEXT_PREVIEW_BYTES = 1024 * 1024;

type PreviewState =
  | { kind: "loading" }
  | { kind: "error"; message: string }
  | { kind: "media"; mime: string; url: string }
  | { kind: "binary"; reason: "office" | "other" }
  | { kind: "text"; text: string; truncated: boolean };

function isLikelyBinary(bytes: Uint8Array): boolean {
  const limit = Math.min(bytes.length, 8192);
  for (let i = 0; i < limit; i++) {
    if (bytes[i] === 0) return true;
  }
  return false;
}

export function deliveryDownloadUrl(taskId: number, file: Pick<DeduplicatedDelivery, "goal_id" | "fact_id">): string {
  return `/api/v1/explorations/${taskId}/deliveries/${file.goal_id}/${file.fact_id}`;
}

export function DeliveryPreviewDialog({
  open,
  onOpenChange,
  taskId,
  file,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  taskId: number;
  file: DeduplicatedDelivery | null;
}) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const [state, setState] = useState<PreviewState>({ kind: "loading" });
  const [viewMode, setViewMode] = useState<"rendered" | "source">("rendered");

  const downloadUrl = file ? deliveryDownloadUrl(taskId, file) : "";
  const isMarkdown = file ? isMarkdownFile(file.name) : false;
  const isCsv = file ? /\.csv$/i.test(file.name) : false;
  const isTsv = file ? /\.tsv$/i.test(file.name) : false;

  useEffect(() => {
    if (!open || !file) return;
    const controller = new AbortController();
    let objectUrl = "";
    setState({ kind: "loading" });
    setViewMode("rendered");

    void (async () => {
      try {
        const resp = await fetch(deliveryDownloadUrl(taskId, file), {
          credentials: "same-origin",
          cache: "no-store",
          signal: controller.signal,
        });
        if (!resp.ok) {
          throw new Error(`HTTP ${resp.status}`);
        }
        const buf = await resp.arrayBuffer();
        if (controller.signal.aborted) return;
        const bytes = new Uint8Array(buf);
        if (/\.(docx|xlsx|pptx)$/i.test(file.name)) {
          setState({ kind: "binary", reason: "office" });
          return;
        }
        const vt = viewerType(bytes, file.name);
        if (vt) {
          objectUrl = URL.createObjectURL(new Blob([bytes], { type: vt }));
          setState({ kind: "media", mime: vt, url: objectUrl });
          return;
        }
        if (isLikelyBinary(bytes)) {
          setState({ kind: "binary", reason: "other" });
          return;
        }
        const truncated = bytes.byteLength > MAX_TEXT_PREVIEW_BYTES;
        const slice = truncated ? bytes.subarray(0, MAX_TEXT_PREVIEW_BYTES) : bytes;
        const text = new TextDecoder("utf-8", { fatal: false }).decode(slice);
        setState({ kind: "text", text, truncated });
      } catch (err) {
        if (controller.signal.aborted) return;
        setState({ kind: "error", message: err instanceof Error ? err.message : String(err) });
      }
    })();

    return () => {
      controller.abort();
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [open, taskId, file]);

  const parsedTable = useMemo(() => {
    if (state.kind !== "text" || (!isCsv && !isTsv)) return null;
    return tableRows(state.text, isTsv ? "\t" : ",");
  }, [state, isCsv, isTsv]);

  const sizeLabel = file ? formatDeliverySize(file.size_bytes) : "";
  const hasText = state.kind === "text" && state.text.trim().length > 0;
  const showMarkdownToggle = state.kind === "text" && isMarkdown && hasText;
  const showTableToggle = state.kind === "text" && parsedTable !== null;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        aria-describedby={undefined}
        dismissOnOutsideClick
        className="flex h-[90dvh] w-[96vw] flex-col gap-0 overflow-hidden p-0 sm:max-w-6xl"
      >
        <div className="flex flex-wrap items-center justify-between gap-2 border-b py-3 pr-12 pl-4">
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
            <DialogTitle className="truncate font-semibold text-sm" title={file?.name}>
              {file?.name ?? ""}
            </DialogTitle>
            {file?.versionIndex != null && (
              <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground">
                v{file.versionIndex}
              </span>
            )}
            {sizeLabel && (
              <Badge variant="outline" className="text-[11px]">
                {sizeLabel}
              </Badge>
            )}
            {state.kind === "text" && state.truncated && (
              <Badge variant="secondary" className="text-[11px]">
                {t("仅显示前 1 MB", "Showing first 1 MB")}
              </Badge>
            )}
          </div>
          <div className="flex shrink-0 items-center gap-2">
            {showMarkdownToggle && (
              <div className="inline-flex rounded-lg bg-muted p-0.5">
                <Button
                  size="sm"
                  variant={viewMode === "rendered" ? "outline" : "ghost"}
                  aria-pressed={viewMode === "rendered"}
                  onClick={() => setViewMode("rendered")}
                >
                  <Eye />
                  {t("预览", "Preview")}
                </Button>
                <Button
                  size="sm"
                  variant={viewMode === "source" ? "outline" : "ghost"}
                  aria-pressed={viewMode === "source"}
                  onClick={() => setViewMode("source")}
                >
                  <CodeXml />
                  {t("源码", "Source")}
                </Button>
              </div>
            )}
            {showTableToggle && (
              <div className="inline-flex rounded-lg bg-muted p-0.5">
                <Button
                  size="sm"
                  variant={viewMode === "rendered" ? "outline" : "ghost"}
                  aria-pressed={viewMode === "rendered"}
                  onClick={() => setViewMode("rendered")}
                >
                  <Table2 />
                  {t("表格", "Table")}
                </Button>
                <Button
                  size="sm"
                  variant={viewMode === "source" ? "outline" : "ghost"}
                  aria-pressed={viewMode === "source"}
                  onClick={() => setViewMode("source")}
                >
                  <CodeXml />
                  {t("源码", "Source")}
                </Button>
              </div>
            )}
            {file && (
              <a
                href={downloadUrl}
                download
                className="inline-flex h-8 items-center gap-1.5 rounded-md border bg-background px-2.5 text-xs hover:bg-muted"
              >
                <Download className="size-3.5" />
                <span>{t("下载", "Download")}</span>
              </a>
            )}
          </div>
        </div>

        <div className="min-h-0 flex-1 overflow-auto overscroll-contain bg-background">
          {state.kind === "loading" && (
            <div className="flex h-full items-center justify-center gap-2 text-muted-foreground text-sm">
              <Loader2 className="size-4 animate-spin" />
              <span>{t("正在加载预览…", "Loading preview…")}</span>
            </div>
          )}

          {state.kind === "error" && (
            <div className="flex h-full flex-col items-center justify-center gap-3 p-6 text-center">
              <p role="alert" className="text-destructive text-sm">
                {t("加载交付快照失败：", "Failed to load delivery snapshot: ")}
                {state.message}
              </p>
              {file && (
                <a
                  href={downloadUrl}
                  download
                  className="inline-flex h-8 items-center gap-1.5 rounded-md border px-3 text-xs hover:bg-muted"
                >
                  <Download className="size-3.5" />
                  <span>{t("改为直接下载", "Download instead")}</span>
                </a>
              )}
            </div>
          )}

          {state.kind === "media" && state.mime.startsWith("image/") && (
            <div className="flex min-h-full items-center justify-center bg-muted/20 p-4">
              <img
                src={state.url}
                alt={file?.name ?? ""}
                className="max-h-[calc(90dvh-5rem)] max-w-full rounded border bg-background object-contain"
              />
            </div>
          )}

          {state.kind === "media" && state.mime === "application/pdf" && (
            <iframe src={state.url} title={file?.name ?? ""} className="h-full w-full border-0" />
          )}

          {state.kind === "media" && state.mime.startsWith("audio/") && (
            <div className="flex h-full items-center justify-center p-6">
              <audio controls src={state.url} className="w-full max-w-xl">
                <track kind="captions" />
              </audio>
            </div>
          )}

          {state.kind === "media" && state.mime.startsWith("video/") && (
            <div className="flex h-full items-center justify-center bg-black/90 p-4">
              <video controls src={state.url} className="max-h-[calc(90dvh-5rem)] max-w-full rounded">
                <track kind="captions" />
              </video>
            </div>
          )}

          {state.kind === "binary" && (
            <div className="flex h-full flex-col items-center justify-center gap-3 p-6 text-center text-muted-foreground text-sm">
              <p>
                {state.reason === "office"
                  ? t(
                      "此类文档暂不支持直接预览，请下载后查看原始排版。",
                      "This document format cannot be previewed inline. Download it to view the original layout.",
                    )
                  : t("二进制文件不支持文本预览，请直接下载查看。", "Binary file preview unavailable; use Download.")}
              </p>
              {file && (
                <a
                  href={downloadUrl}
                  download
                  className="inline-flex h-8 items-center gap-1.5 rounded-md border bg-background px-3 text-foreground text-xs hover:bg-muted"
                >
                  <Download className="size-3.5" />
                  <span>{t("下载文件", "Download file")}</span>
                </a>
              )}
            </div>
          )}

          {state.kind === "text" && !hasText && (
            <p className="p-8 text-center text-muted-foreground text-sm">{t("文件为空", "Empty file")}</p>
          )}

          {state.kind === "text" && hasText && showMarkdownToggle && viewMode === "rendered" && (
            <div className="px-4 py-5 sm:px-8 [&_.task-list-item]:list-none [&_blockquote]:text-muted-foreground [&_code]:rounded [&_h1]:border-b [&_h1]:pb-3 [&_h4]:font-semibold [&_hr]:my-5 [&_li_code]:px-1 [&_p_code]:px-1 [&_pre]:rounded-lg [&_table]:min-w-full [&_td]:min-w-24 [&_td]:align-top [&_th]:min-w-24">
              <Markdown text={state.text} />
            </div>
          )}

          {state.kind === "text" && hasText && showTableToggle && parsedTable && viewMode === "rendered" && (
            <div className="p-4">
              <div className="overflow-auto rounded-lg border">
                <table className="w-full border-collapse text-left font-mono text-xs">
                  <tbody>
                    {parsedTable.map((row, ri) => (
                      <tr key={ri} className={ri === 0 ? "bg-muted font-semibold" : "border-t"}>
                        {row.map((cell, ci) => (
                          <td key={ci} className="border-r px-2.5 py-1.5 align-top">
                            {cell}
                          </td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          )}

          {state.kind === "text" && hasText && ((!showMarkdownToggle && !showTableToggle) || viewMode === "source") && (
            <pre className="whitespace-pre-wrap break-words p-4 font-mono text-xs leading-relaxed sm:p-6">
              {state.text}
            </pre>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
