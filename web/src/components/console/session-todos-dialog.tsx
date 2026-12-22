"use client";

import { useState } from "react";

import { CheckCircle2, Circle, ListTodo, LoaderCircle } from "lucide-react";

import { ModuleBlock, moduleToneClass } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Progress } from "@/components/ui/progress";
import { summarizeTodoCounts } from "@/lib/agent-activity";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import type { SessionTodos, TodoItem } from "@/lib/runtime-api";
import { cn } from "@/lib/utils";

export type TodoGroup = {
  key: string;
  label: string;
  todos: SessionTodos;
};

function TodoStatusIcon({ status }: { status: string }) {
  if (status === "completed") {
    return <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-emerald-500" aria-hidden />;
  }
  if (status === "in_progress") {
    return <LoaderCircle className="mt-0.5 size-4 shrink-0 text-blue-500 motion-safe:animate-spin" aria-hidden />;
  }
  return <Circle className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />;
}

function TodoStatusBadge({ status }: { status: string }) {
  const { locale } = useLocale();
  const copy = consoleCopy[locale].todos;
  if (status === "completed") {
    return (
      <Badge variant="secondary" className="shrink-0 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300">
        {copy.completed}
      </Badge>
    );
  }
  if (status === "in_progress") {
    return (
      <Badge variant="secondary" className="shrink-0 bg-blue-500/10 text-blue-700 dark:text-blue-300">
        {copy.inProgress}
      </Badge>
    );
  }
  return (
    <Badge variant="outline" className="shrink-0 text-muted-foreground">
      {status === "pending" ? copy.pending : status}
    </Badge>
  );
}

function TodoItemsList({ items }: { items: TodoItem[] }) {
  const seen = new Map<string, number>();
  return (
    <ul className="space-y-1.5">
      {items.map((item) => {
        const count = (seen.get(item.content) ?? 0) + 1;
        seen.set(item.content, count);
        const done = item.status === "completed";
        const active = item.status === "in_progress";
        return (
          <li
            key={`${item.content}#${count}`}
            className={cn(
              "flex items-start justify-between gap-2.5 rounded-lg border px-3 py-2 text-sm",
              active ? "border-blue-500/30 bg-blue-500/5 font-medium" : "border-background/70 bg-background/75",
              done && "bg-background/50",
            )}
          >
            <div className="flex min-w-0 flex-1 items-start gap-2">
              <TodoStatusIcon status={item.status} />
              <span
                className={cn(
                  "wrap-anywhere whitespace-pre-wrap leading-relaxed",
                  done && "text-muted-foreground line-through",
                )}
              >
                {item.content}
              </span>
            </div>
            <TodoStatusBadge status={item.status} />
          </li>
        );
      })}
    </ul>
  );
}

function formatUpdatedTime(iso?: string) {
  if (!iso) return "";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "";
  return date.toLocaleTimeString();
}

export function SessionTodosControl({
  title,
  todos,
  groups,
}: {
  title: string;
  todos?: SessionTodos | null;
  groups?: TodoGroup[];
}) {
  const { locale } = useLocale();
  const copy = consoleCopy[locale].todos;
  const [open, setOpen] = useState(false);

  const isGrouped = groups !== undefined;
  const aggregateItems = isGrouped ? groups.flatMap((group) => group.todos.items) : (todos?.items ?? []);
  const counts = summarizeTodoCounts(aggregateItems);
  const allDone = counts.total > 0 && counts.completed === counts.total;
  const updatedText = formatUpdatedTime(todos?.updated_at);

  let statusToneClass: string | undefined;
  if (allDone) statusToneClass = "text-emerald-500";
  else if (counts.inProgress > 0) statusToneClass = "text-blue-500";
  const iconClass = cn("size-3.5 shrink-0", statusToneClass);
  const buttonLabel = counts.total > 0 ? `${copy.button} (${counts.completed}/${counts.total})` : copy.button;

  return (
    <>
      <Button
        type="button"
        size="sm"
        variant="outline"
        aria-label={buttonLabel}
        title={buttonLabel}
        onClick={() => setOpen(true)}
      >
        <ListTodo className={iconClass} />
        <span className="hidden sm:inline">{copy.button}</span>
        {counts.total > 0 && (
          <span className="font-mono text-[11px] text-muted-foreground">
            {counts.completed}/{counts.total}
          </span>
        )}
      </Button>

      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent
          className={cn("sm:max-w-xl", moduleToneClass("amber"))}
          dismissOnOutsideClick
          aria-describedby={undefined}
        >
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 wrap-anywhere pr-6">
              <ListTodo className="size-4 shrink-0" />
              <span>
                {copy.title} · {title}
              </span>
            </DialogTitle>
          </DialogHeader>

          {counts.total === 0 ? (
            <div className="flex flex-col items-center justify-center gap-2 py-8 text-center text-muted-foreground text-sm">
              <ListTodo className="size-7 opacity-40" aria-hidden />
              <p>{isGrouped ? copy.emptyAll : copy.empty}</p>
            </div>
          ) : (
            <div className="space-y-3">
              <ModuleBlock>
                <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                  <span className="font-medium text-muted-foreground">{copy.progress}</span>
                  <span className="font-mono font-medium">
                    {counts.completed}/{counts.total} ({counts.percent}%)
                  </span>
                </div>
                <Progress value={counts.percent} className="h-2" />
                <div className="flex flex-wrap items-center gap-1.5 text-xs">
                  {counts.inProgress > 0 && (
                    <Badge variant="secondary" className="bg-blue-500/10 text-blue-700 dark:text-blue-300">
                      {copy.inProgress} · {counts.inProgress}
                    </Badge>
                  )}
                  {counts.pending > 0 && (
                    <Badge variant="outline" className="text-muted-foreground">
                      {copy.pending} · {counts.pending}
                    </Badge>
                  )}
                  <Badge variant="secondary" className="bg-emerald-500/10 text-emerald-700 dark:text-emerald-300">
                    {copy.completed} · {counts.completed}
                  </Badge>
                  {!isGrouped && updatedText && (
                    <span className="ml-auto text-[11px] text-muted-foreground">
                      {copy.updatedAt} · {updatedText}
                    </span>
                  )}
                </div>
              </ModuleBlock>

              <div className="max-h-[55dvh] space-y-3 overflow-y-auto pr-1">
                {isGrouped ? (
                  groups.map((group) => {
                    const groupCounts = summarizeTodoCounts(group.todos.items);
                    const groupUpdated = formatUpdatedTime(group.todos.updated_at);
                    return (
                      <ModuleBlock key={group.key}>
                        <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                          <span className="font-medium wrap-anywhere">{group.label}</span>
                          <span className="font-mono text-muted-foreground">
                            {groupCounts.completed}/{groupCounts.total}
                            {groupUpdated ? ` · ${groupUpdated}` : ""}
                          </span>
                        </div>
                        <TodoItemsList items={group.todos.items} />
                      </ModuleBlock>
                    );
                  })
                ) : (
                  <TodoItemsList items={todos?.items ?? []} />
                )}
              </div>
            </div>
          )}

          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setOpen(false)}>
              {copy.close}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
