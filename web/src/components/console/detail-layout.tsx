"use client";

import { type ReactNode, useEffect, useState } from "react";

import Link from "next/link";

import { ArrowLeft } from "lucide-react";

import { Button } from "@/components/ui/button";
import { DETAIL_LIST_PAGE_SIZE, paginateItems } from "@/lib/list-page";
import { useLocale } from "@/lib/locale";
import { cn } from "@/lib/utils";

export type ModuleTone = "sky" | "teal" | "amber" | "violet" | "emerald" | "indigo" | "rose" | "slate";

const TONE: Record<ModuleTone, string> = {
  sky: "border-sky-200/80 bg-sky-50/80 dark:border-sky-400/25 dark:bg-sky-500/10",
  teal: "border-teal-200/80 bg-teal-50/80 dark:border-teal-400/25 dark:bg-teal-500/10",
  amber: "border-amber-200/80 bg-amber-50/80 dark:border-amber-400/25 dark:bg-amber-500/10",
  violet: "border-violet-200/80 bg-violet-50/80 dark:border-violet-400/25 dark:bg-violet-500/10",
  emerald: "border-emerald-200/80 bg-emerald-50/80 dark:border-emerald-400/25 dark:bg-emerald-500/10",
  indigo: "border-indigo-200/80 bg-indigo-50/80 dark:border-indigo-400/25 dark:bg-indigo-500/10",
  rose: "border-rose-200/80 bg-rose-50/80 dark:border-rose-400/25 dark:bg-rose-500/10",
  slate: "border-border bg-card",
};

export function moduleToneClass(tone: ModuleTone = "slate") {
  return TONE[tone];
}

export function BackButton({
  href,
  onClick,
  disabled,
  children,
  className,
}: {
  href?: string;
  onClick?: () => void;
  disabled?: boolean;
  children: ReactNode;
  className?: string;
}) {
  const classes = cn(
    "group/back max-w-full gap-1.5 border-primary/25 bg-secondary/90 px-3 font-medium text-foreground shadow-xs hover:border-primary/50 hover:bg-primary/10 hover:text-primary dark:border-primary/30 dark:bg-secondary/80 dark:hover:bg-primary/20",
    className,
  );
  const content = (
    <>
      <ArrowLeft className="size-4 shrink-0 transition-transform duration-150 group-hover/back:-translate-x-0.5" />
      <span className="truncate">{children}</span>
    </>
  );
  if (href) {
    return (
      <Button asChild variant="outline" size="default" className={classes}>
        <Link href={href}>{content}</Link>
      </Button>
    );
  }
  return (
    <Button type="button" variant="outline" size="default" disabled={disabled} onClick={onClick} className={classes}>
      {content}
    </Button>
  );
}

export function ModuleCard({
  tone = "slate",
  title,
  icon,
  actions,
  description,
  children,
  className,
  id,
}: {
  tone?: ModuleTone;
  title?: ReactNode;
  icon?: ReactNode;
  actions?: ReactNode;
  description?: ReactNode;
  children: ReactNode;
  className?: string;
  id?: string;
}) {
  return (
    <section
      id={id}
      className={cn(
        "min-w-0 space-y-3 rounded-xl border p-4 text-sm shadow-xs sm:p-5",
        moduleToneClass(tone),
        className,
      )}
    >
      {(title != null || actions != null) && (
        <div className="flex flex-wrap items-start justify-between gap-3">
          {title && (
            <h2 className="flex min-w-0 items-center gap-2 font-semibold">
              {icon}
              <span className="wrap-anywhere min-w-0">{title}</span>
            </h2>
          )}
          {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
        </div>
      )}
      {description && <div className="text-muted-foreground text-xs leading-relaxed">{description}</div>}
      {children}
    </section>
  );
}

export function ModuleBlock({
  title,
  children,
  className,
}: {
  title?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "min-w-0 space-y-2 rounded-lg border border-background/70 bg-background/75 p-3 dark:border-white/10 dark:bg-background/40",
        className,
      )}
    >
      {title && <h3 className="font-medium text-muted-foreground text-xs tracking-wide">{title}</h3>}
      {children}
    </div>
  );
}

export function ListPager({
  page,
  pages,
  total,
  onPage,
  hasPrev,
  hasNext,
  onPrev,
  onNext,
}: {
  page: number;
  pages: number;
  total: number;
  onPage?: (page: number) => void;
  hasPrev?: boolean;
  hasNext?: boolean;
  onPrev?: () => void;
  onNext?: () => void;
}) {
  const zh = useLocale().locale === "zh";
  const prev = hasPrev ?? page > 0;
  const next = hasNext ?? page + 1 < pages;
  if (!prev && !next && total <= DETAIL_LIST_PAGE_SIZE) return null;
  return (
    <div className="flex flex-wrap items-center gap-2 pt-1">
      <span className="mr-auto text-muted-foreground text-xs">
        {zh ? `共 ${total} 条` : `${total} items`}
        {pages > 1 ? ` · ${page + 1} / ${pages}` : ""}
      </span>
      <Button
        type="button"
        variant="outline"
        size="sm"
        disabled={!prev}
        onClick={() => (onPrev ? onPrev() : onPage?.(page - 1))}
      >
        {zh ? "上一页" : "Previous"}
      </Button>
      <Button
        type="button"
        variant="outline"
        size="sm"
        disabled={!next}
        onClick={() => (onNext ? onNext() : onPage?.(page + 1))}
      >
        {zh ? "下一页" : "Next"}
      </Button>
    </div>
  );
}

export function usePagedItems<T>(items: T[], resetKey: string | number = items.length, size = DETAIL_LIST_PAGE_SIZE) {
  const [page, setPage] = useState(0);
  // biome-ignore lint/correctness/useExhaustiveDependencies: reset when the list identity changes
  useEffect(() => {
    setPage(0);
  }, [resetKey]);
  const paged = paginateItems(items, page, size);
  useEffect(() => {
    if (page !== paged.page) setPage(paged.page);
  }, [page, paged.page]);
  return { ...paged, setPage };
}
