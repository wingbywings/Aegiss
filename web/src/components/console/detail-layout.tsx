"use client";

import { type ComponentProps, type HTMLAttributes, type ReactNode, useEffect, useState } from "react";

import Link from "next/link";

import { ArrowLeft, ChevronRight, type LucideIcon, Search } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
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

// Inset surface for rows and nested groups inside a module card.
export const moduleInsetClass =
  "rounded-lg border border-background/70 bg-background/75 dark:border-white/10 dark:bg-background/40";

export function ModuleRow({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn(moduleInsetClass, "min-w-0 p-3", className)} {...props} />;
}

export function EmptyState({
  icon: Icon,
  children,
  className,
}: {
  icon?: LucideIcon;
  children: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("flex flex-col items-center gap-3 py-12 text-center text-sm text-muted-foreground", className)}>
      {Icon && <Icon className="size-8" aria-hidden="true" />}
      {children}
    </div>
  );
}

export function PageHeader({
  icon: Icon,
  title,
  meta,
  description,
  actions,
  className,
}: {
  icon?: LucideIcon;
  title: ReactNode;
  meta?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  className?: string;
}) {
  return (
    <header className={cn("flex flex-wrap items-center justify-between gap-3", className)}>
      <div className="min-w-0 space-y-1">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <h1 className="flex min-w-0 items-center gap-2 font-semibold text-xl">
            {Icon && <Icon className="size-5 shrink-0" aria-hidden="true" />}
            <span className="wrap-anywhere min-w-0">{title}</span>
          </h1>
          {/* Kept outside the h1 so the heading name stays exactly the title. */}
          {meta && <span className="text-xs text-muted-foreground">{meta}</span>}
        </div>
        {description && <p className="text-muted-foreground text-sm">{description}</p>}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </header>
  );
}

export function SearchField({ className, ...props }: ComponentProps<typeof Input>) {
  return (
    <div className={cn("relative w-full sm:max-w-xs", className)}>
      <Search className="absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
      <Input className="pl-8" type="search" {...props} />
    </div>
  );
}

export type NavItem = { id: string; label: ReactNode; icon?: LucideIcon };

const TAB_ROW = "flex items-center justify-between gap-3 border-b";
const TAB_SCROLL = "min-w-0 overflow-x-auto pb-1";
// Secondary tabs sit under a section row: smaller, muted, primary underline.
const SUB_TAB =
  "h-8 gap-1.5 px-2.5 text-xs text-muted-foreground data-active:text-primary data-active:after:bg-primary [&_svg:not([class*='size-'])]:size-3.5";

/** Line tabs for content that switches in place. Role=tab. */
export function TabRow({
  label,
  items,
  value,
  onChange,
  variant = "default",
  trailing,
  className,
  children,
}: {
  label: string;
  items: NavItem[];
  value: string;
  onChange: (id: string) => void;
  variant?: "default" | "sub";
  trailing?: ReactNode;
  className?: string;
  children?: ReactNode;
}) {
  return (
    <Tabs activationMode="manual" value={value} onValueChange={onChange} className={cn("min-w-0 gap-4", className)}>
      <div className={cn("flex items-center justify-between gap-3", variant === "default" && "border-b")}>
        <div className={TAB_SCROLL}>
          <TabsList variant="line" aria-label={label}>
            {items.map(({ id, label: text, icon: Icon }) => (
              <TabsTrigger key={id} value={id} className={cn("px-3", variant === "sub" && SUB_TAB)}>
                {Icon && <Icon aria-hidden="true" />}
                {text}
              </TabsTrigger>
            ))}
          </TabsList>
        </div>
        {trailing}
      </div>
      {children}
    </Tabs>
  );
}

const LINE_TAB =
  "relative inline-flex h-9 shrink-0 items-center gap-1.5 rounded-md border border-transparent px-3 text-sm font-medium whitespace-nowrap text-foreground/60 transition-all hover:text-foreground focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 focus-visible:outline-1 focus-visible:outline-ring [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4";
const LINE_TAB_ACTIVE = "text-foreground after:absolute after:inset-x-0 after:h-0.5 after:content-['']";
// Secondary tabs sit under a section row: smaller, muted, primary underline.
const LINE_SUB_TAB =
  "h-8 gap-1.5 px-2.5 text-xs after:bottom-[-1px] after:bg-primary [&_svg:not([class*='size-'])]:size-3.5";
const LINE_TAB_UNDERLINE = "after:bottom-[-5px] after:bg-foreground";

/** Line tabs for URL-driven pages. Buttons inside nav, so links and history keep working. */
export function LineNav({
  label,
  items,
  value,
  onChange,
  variant = "default",
  trailing,
  className,
}: {
  label: string;
  items: NavItem[];
  value: string;
  onChange: (id: string) => void;
  variant?: "default" | "sub";
  trailing?: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn(variant === "default" && TAB_ROW, className)}>
      <nav aria-label={label} className={TAB_SCROLL}>
        <div className="inline-flex items-center gap-1 p-[3px]">
          {items.map(({ id, label: text, icon: Icon }) => (
            <button
              type="button"
              key={id}
              aria-current={id === value ? "page" : undefined}
              className={cn(
                LINE_TAB,
                id === value && LINE_TAB_ACTIVE,
                variant === "default" ? id === value && LINE_TAB_UNDERLINE : LINE_SUB_TAB,
              )}
              onClick={() => {
                if (id !== value) onChange(id);
              }}
            >
              {Icon && <Icon aria-hidden="true" />}
              {text}
            </button>
          ))}
        </div>
      </nav>
      {trailing}
    </div>
  );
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
  collapsible = false,
  defaultOpen = true,
}: {
  tone?: ModuleTone;
  title?: ReactNode;
  icon?: ReactNode;
  actions?: ReactNode;
  description?: ReactNode;
  children: ReactNode;
  className?: string;
  id?: string;
  collapsible?: boolean;
  defaultOpen?: boolean;
}) {
  const zh = useLocale().locale === "zh";
  const [open, setOpen] = useState(defaultOpen);
  const body = (
    <>
      {description && <div className="text-muted-foreground text-xs leading-relaxed">{description}</div>}
      {children}
    </>
  );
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
              {collapsible && (
                <button
                  type="button"
                  className="inline-flex size-6 shrink-0 items-center justify-center rounded-md hover:bg-background/70"
                  aria-expanded={open}
                  aria-label={open ? (zh ? "收起" : "Collapse") : zh ? "展开" : "Expand"}
                  onClick={() => setOpen((value) => !value)}
                >
                  <ChevronRight className={cn("size-4 transition-transform", open && "rotate-90")} />
                </button>
              )}
              {icon}
              <span className="wrap-anywhere min-w-0">{title}</span>
            </h2>
          )}
          {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
        </div>
      )}
      {collapsible ? open && body : body}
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
