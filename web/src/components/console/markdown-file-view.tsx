"use client";

import { type ReactNode, useState } from "react";

import { CodeXml, Eye, Maximize2 } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { useLocale } from "@/lib/locale";

import Markdown from "./markdown";

export function MarkdownFileView({
  path,
  text,
  partial,
  children,
}: {
  path: string;
  text: string;
  partial: boolean;
  children: ReactNode;
}) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const hasText = !!text.trim();
  const [preview, setPreview] = useState(hasText);
  const partialNote = partial && (
    <span className="shrink-0 text-muted-foreground text-xs">{t("仅显示部分内容", "Partial preview")}</span>
  );
  const report = (
    <div className="px-3 py-4 sm:px-6 [&_.task-list-item]:list-none [&_blockquote]:text-muted-foreground [&_code]:rounded [&_h1]:border-b [&_h1]:pb-3 [&_h4]:font-semibold [&_hr]:my-5 [&_li_code]:px-1 [&_p_code]:px-1 [&_pre]:rounded-lg [&_table]:min-w-full [&_td]:min-w-24 [&_td]:align-top [&_th]:min-w-24">
      <Markdown text={text} />
    </div>
  );

  return (
    <div className="min-w-0 space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex rounded-lg bg-muted p-0.5">
          <Button
            size="sm"
            variant={preview ? "outline" : "ghost"}
            aria-pressed={preview}
            onClick={() => setPreview(true)}
          >
            <Eye />
            {t("预览", "Preview")}
          </Button>
          <Button
            size="sm"
            variant={preview ? "ghost" : "outline"}
            aria-pressed={!preview}
            onClick={() => setPreview(false)}
          >
            <CodeXml />
            {t("源码", "Source")}
          </Button>
        </div>
        {partialNote}
        {preview && hasText && (
          <Dialog>
            <DialogTrigger asChild>
              <Button size="sm" variant="ghost">
                <Maximize2 />
                {t("放大阅读", "Expand")}
              </Button>
            </DialogTrigger>
            <DialogContent
              aria-describedby={undefined}
              className="flex h-[90dvh] flex-col gap-0 overflow-hidden p-0 sm:max-w-6xl"
            >
              <DialogTitle className="flex min-w-0 items-center gap-2 border-b py-3 pr-12 pl-4 text-sm">
                <span className="truncate" title={path}>
                  {path}
                </span>
                {partialNote}
              </DialogTitle>
              <div className="min-h-0 overflow-auto overscroll-contain">{report}</div>
            </DialogContent>
          </Dialog>
        )}
      </div>
      {preview ? (
        <div className="max-h-[65dvh] overflow-auto rounded-lg border bg-background">
          {hasText ? report : <p className="p-6 text-center text-muted-foreground">{t("文件为空", "Empty file")}</p>}
        </div>
      ) : (
        children
      )}
    </div>
  );
}
