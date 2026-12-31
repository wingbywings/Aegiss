"use client";

import { type ReactNode, useEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { useLocale } from "@/lib/locale";
import { cn } from "@/lib/utils";

export function ClampContent({
  children,
  className,
  collapsedClassName = "max-h-40",
  expandedClassName,
}: {
  children: ReactNode;
  className?: string;
  collapsedClassName?: string;
  expandedClassName?: string;
}) {
  const zh = useLocale().locale === "zh";
  const ref = useRef<HTMLDivElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [overflows, setOverflows] = useState(false);
  const toggleLabel = expanded ? (zh ? "收起" : "Collapse") : zh ? "展开" : "Expand";

  // biome-ignore lint/correctness/useExhaustiveDependencies: remeasure when content or collapsed height changes
  useEffect(() => {
    const el = ref.current;
    if (!el || expanded) return;
    const measure = () => setOverflows(el.scrollHeight > el.clientHeight + 2);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [children, collapsedClassName, expanded]);

  return (
    <div className={cn("min-w-0 space-y-1.5", className)}>
      <div
        ref={ref}
        className={cn("min-w-0", !expanded && cn(collapsedClassName, "overflow-hidden"), expanded && expandedClassName)}
      >
        {children}
      </div>
      {(overflows || expanded) && (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="h-7 px-2 text-xs"
          aria-expanded={expanded}
          onClick={() => setExpanded((value) => !value)}
        >
          {toggleLabel}
        </Button>
      )}
    </div>
  );
}
