"use client";

import { LoaderCircle } from "lucide-react";

import { Button } from "@/components/ui/button";
import { useLocale } from "@/lib/locale";

export function TranscriptHistory({
  loading,
  hasMore,
  error,
  onRetry,
}: {
  loading: boolean;
  hasMore: boolean;
  error: string;
  onRetry: () => void;
}) {
  const zh = useLocale().locale === "zh";

  if (loading) {
    return (
      <div className="flex items-center justify-center gap-1.5 py-2 text-muted-foreground text-xs">
        <LoaderCircle aria-hidden className="size-3.5 motion-safe:animate-spin" />
        <span>{zh ? "加载更早的记录…" : "Loading earlier activity…"}</span>
      </div>
    );
  }

  if (error) {
    return (
      <div className="flex flex-wrap items-center justify-center gap-2 py-2 text-xs">
        <span role="alert" className="text-destructive">
          {error}
        </span>
        <Button type="button" variant="outline" size="sm" className="h-6 px-2 text-xs" onClick={onRetry}>
          {zh ? "重试" : "Retry"}
        </Button>
      </div>
    );
  }

  if (hasMore) {
    return (
      <div className="flex justify-center py-1">
        <button
          type="button"
          onClick={onRetry}
          className="text-muted-foreground text-xs hover:text-foreground hover:underline"
        >
          {zh ? "向上滚动或点击加载更早的记录" : "Scroll up or click to load earlier activity"}
        </button>
      </div>
    );
  }

  return null;
}
